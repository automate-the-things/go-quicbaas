package server

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/rollout"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

var (
	_ serviceplane.Roller       = configRoller{}
	_ serviceplane.OwnedDeleter = configRoller{}
	_ servicePlaneResumer       = configRoller{}
	_ rollout.ConfigVersions    = serviceConfigVersions{}
)

// servicePlaneRoller builds the node's one rollout controller over plane:
// it claims slot records through guard, reads them from kv, steps only
// while leader answers that this node leads (nil is always leader),
// verifies releases against the runtime's keyring and drives the plane's
// own slot verbs, appraising each filled slot with the runtime's
// Appraiser.
//
// It answers nil, failing closed, when the runtime supplies no Appraiser,
// or a Verifier that is not a non-empty serviceplane.Keyring: the plane
// then has no Roller and a release redeploy answers ErrConfig. On a node
// whose Launcher is the node's own container launcher, which delivers
// parameters, the Roller also follows rollOnChange references
// (configRoller).
func (s *Server) servicePlaneRoller(rt service.ServicePlaneRuntime, plane *serviceplane.Plane, guard serviceplane.Guard, kv serviceplane.Reader, leader scheduler.LeaderChecker) serviceplane.Roller {
	if rt.Appraiser == nil || plane == nil {
		return nil
	}
	keyring, ok := rt.Verifier.(serviceplane.Keyring)
	if !ok || len(keyring) == 0 {
		return nil
	}
	strategy := rollout.NewPlaneStrategy(plane, rt.Appraiser)
	strategy.Log = rt.TransparencyLog
	c := &rollout.Controller{
		ID: s.servicePlaneRollerID(), Guard: guard, KV: kv, Leader: leader, Verifier: keyring,
		Strategy: strategy,
	}
	roller := rollout.PlaneRoller{Controller: c}
	l, ok := rt.Launcher.(*containerLauncher)
	if !ok || l == nil {
		return roller
	}
	return configRoller{PlaneRoller: roller, config: &rollout.ConfigReconciler{
		Controller: c, Services: plane, Versions: serviceConfigVersions{launcher: l},
	}}
}

// configRoller is the node's PlaneRoller that also rolls a service again
// when a parameter it references with rollOnChange has changed.
type configRoller struct {
	rollout.PlaneRoller
	config *rollout.ConfigReconciler
}

// ReconcileConfig runs one pass over the services rolled out as a release
// and answers the slots of each it rolled again.
func (r configRoller) ReconcileConfig(ctx context.Context) ([]*rollout.Slots, error) {
	return r.config.Reconcile(ctx)
}

// serviceConfigVersions answers parameter versions as a launch through
// launcher records them.
type serviceConfigVersions struct{ launcher *containerLauncher }

// Version answers the version now of the parameter at path, under the
// launch's own check: the role svc is bound to must hold the parameters
// read permission in svc's tenant. It asks for no decryption, and neither
// its answer nor its error carries the value.
func (v serviceConfigVersions) Version(ctx context.Context, svc *serviceplane.Service, path string) (string, error) {
	unresolved := func(err error) error {
		return &ConfigUnresolvedError{Tenant: svc.Tenant, Service: svc.Name, Source: orchestration.ConfigSourceParameter, Path: path, Err: err}
	}
	c := &serviceConfig{launcher: v.launcher, svc: svc}
	reader, err := c.reader()
	if err != nil {
		return "", unresolved(err)
	}
	subject, err := c.subject()
	if err != nil {
		return "", unresolved(err)
	}
	// The node reads for the service it rolls out: no user is behind the call,
	// and the service's own subject is checked before the read.
	tenantCtx := auth.NewSystemContext(tenantctx.WithTenant(ctx, svc.Tenant))
	if err := v.launcher.authorizer.Authorize(tenantCtx, subject, serviceConfigResource, serviceConfigAction); err != nil {
		return "", unresolved(fmt.Errorf("role %q may not read parameters: %w", svc.Manifest.Role, err))
	}
	resp, err := reader.GetParameter(tenantCtx, &interfaces.GetParameterRequest{Path: path, WithDecryption: false})
	if err != nil {
		return "", unresolved(err)
	}
	if resp == nil || resp.Parameter == nil {
		return "", unresolved(errors.New("the parameter store answered no parameter"))
	}
	return parameterVersion(resp.Parameter), nil
}

// servicePlaneLeader is the leadership the rollout controller checks before
// each step. A cluster-like node asks go-qrdb, live, who leads the platform
// shard, as the clustered scheduler does (schedulerClustering). A standalone
// node is its own leader: it answers nil, which rollout.Controller reads as
// always leader.
func (s *Server) servicePlaneLeader(shard *qrdbsdk.Client) scheduler.LeaderChecker {
	if shard == nil || !config.IsClusterLikeMode(s.getEffectiveMode()) {
		return nil
	}
	return service.NewQRDBLeaderChecker(shard, qbshards.PlatformShardID, s.config.Raft.NodeID)
}

// servicePlaneResumer is the Roller the node's recovery asks to take over
// rollouts in flight; rollout.PlaneRoller is one.
type servicePlaneResumer interface {
	ResumeAll(ctx context.Context) ([]*rollout.Slots, error)
}

// resumeServicePlaneRollouts takes over the rollouts in flight when the
// plane has the node's rollout controller and this node leads. A plane
// with no Roller, or a follower, does nothing. It then rolls the services
// whose rollOnChange parameters changed, when the Roller follows them.
func (s *Server) resumeServicePlaneRollouts(ctx context.Context, plane *serviceplane.Plane) {
	if plane == nil {
		return
	}
	resumer, ok := plane.Roller().(servicePlaneResumer)
	if !ok {
		return
	}
	resumed, err := resumer.ResumeAll(ctx)
	if err != nil && !errors.Is(err, rollout.ErrNotLeader) {
		s.logger.WithError(err).Warn("service plane: rollouts in flight not all resumed")
	}
	for _, slots := range resumed {
		if slots == nil {
			continue
		}
		phase := rollout.Phase("")
		if slots.Rollout != nil {
			phase = slots.Rollout.Phase
		}
		s.logger.Infof("service plane: resumed the rollout of %s/%s: %s", slots.Tenant, slots.Service, phase)
	}
	follower, ok := resumer.(interface {
		ReconcileConfig(ctx context.Context) ([]*rollout.Slots, error)
	})
	if !ok {
		return
	}
	rolled, err := follower.ReconcileConfig(ctx)
	if err != nil && !onlyNotLeader(err) {
		s.logger.WithError(err).Warn("service plane: changed service configuration not all rolled out")
	}
	for _, slots := range rolled {
		s.logger.Infof("service plane: rolled %s/%s again: its configuration changed", slots.Tenant, slots.Service)
	}
}

// onlyNotLeader reports whether err is rollout.ErrNotLeader and joins no
// other error, which a pass that lost the lead midway may answer with it.
func onlyNotLeader(err error) bool {
	var joined interface{ Unwrap() []error }
	if !errors.As(err, &joined) {
		return errors.Is(err, rollout.ErrNotLeader)
	}
	for _, e := range joined.Unwrap() {
		if !onlyNotLeader(e) {
			return false
		}
	}
	return true
}

// servicePlaneRollerID names the node's controller in the rollouts it
// claims: its raft node ID in decimal, or "node" when it has none.
func (s *Server) servicePlaneRollerID() string {
	if s.config == nil || s.config.Raft.NodeID == 0 {
		return "node"
	}
	return strconv.FormatUint(s.config.Raft.NodeID, 10)
}
