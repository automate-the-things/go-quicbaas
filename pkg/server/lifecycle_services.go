package server

import (
	"context"
	"errors"
	"sync"
	"time"

	ggrpc "google.golang.org/grpc"

	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/cas"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
)

// errServicePlaneStore reports a node whose platform shard is not up yet.
var errServicePlaneStore = errors.New("service plane: the platform shard's qrdb client is not available")

// servicePlaneResolver builds the node's service plane on first use, over
// the platform shard: writes through cas.Writer, reads through the shard's KV.
// A failed build is retried on the next call; a built plane is kept. When
// the runtime supplies an appraiser, the plane's Roller is the node's one
// rollout controller, gated by the shard's raft leader, over the same writer.
func (s *Server) servicePlaneResolver(rt service.ServicePlaneRuntime) service.ServicePlaneResolver {
	var mu sync.Mutex
	var plane *serviceplane.Plane
	return func(ctx context.Context) (*serviceplane.Plane, error) {
		mu.Lock()
		defer mu.Unlock()
		if plane != nil {
			return plane, nil
		}
		if s.qrdbClient == nil {
			return nil, errServicePlaneStore
		}
		shard, err := s.qrdbClient.ForShard(qbshards.PlatformShardID)
		if err != nil {
			return nil, err
		}
		tx, err := s.sdlcTransactor(shard)
		if err != nil {
			return nil, err
		}
		writer, err := cas.NewWriter(tx, shard.KV(), nil)
		if err != nil {
			return nil, err
		}
		store, err := serviceplane.NewStore(writer, serviceplane.QRDBReader(shard.KV()))
		if err != nil {
			return nil, err
		}
		gs, err := s.servicePlaneGrants(ctx, rt, shard)
		if err != nil {
			return nil, err
		}
		cfg := serviceplane.Config{Store: store, Verifier: rt.Verifier, Launcher: rt.Launcher, Grants: gs}
		// Jobs run where the node's own container launcher runs them: its
		// instances are placed through the placement engine on the same
		// shard, and this node launches the ones placed on it. A composed
		// launcher or verifier that cannot serve jobs leaves them refused.
		if l, ok := rt.Launcher.(*containerLauncher); ok {
			if _, ok := rt.Verifier.(serviceplane.JobVerifier); ok {
				cfg.Placer, cfg.Node = placement.NewFromClient(shard), l.node
				cfg.Scheduler = servicePlaneScheduler{engine: s.schedulerEngine}
			}
		}
		built, err := serviceplane.NewPlane(cfg)
		if err != nil {
			return nil, err
		}
		leader := s.servicePlaneLeader(shard)
		if r := s.servicePlaneRoller(rt, built, writer, serviceplane.QRDBReader(shard.KV()), leader); r != nil {
			built.SetRoller(r)
		}
		if l, ok := rt.Launcher.(*containerLauncher); ok {
			l.health.setPlane(built)
		}
		plane = built
		return plane, nil
	}
}

// servicePlaneRecoveryInterval is how often the node settles abandoned
// service claims: a verb whose holder crashed, or whose settlement write
// failed, leaves its service transitioning until this recovers it halted.
const servicePlaneRecoveryInterval = time.Minute

// serviceJobInterval is how often the node launches the job instances placed
// on it and reads the exits of those it runs. An attempt takes about two of
// these ticks beyond its unit's own run time.
const serviceJobInterval = 5 * time.Second

// startServicePlaneRecovery runs Plane.Recover now and every
// servicePlaneRecoveryInterval, and Plane.ReconcileJobs every
// serviceJobInterval, until shutdown. A plane that cannot be built
// yet (the platform shard is not up) is retried on the next tick. Each tick
// also lets the leader take over the service rollouts in flight.
func (s *Server) startServicePlaneRecovery(resolve service.ServicePlaneResolver) {
	s.stopServicePlaneRecovery()
	ctx, stop := context.WithCancel(context.Background())
	loop := &orchestrationSweeps{stop: stop, done: make(chan struct{})}
	s.servicePlaneRecovery = loop
	go func() {
		defer close(loop.done)
		ticker := time.NewTicker(servicePlaneRecoveryInterval)
		defer ticker.Stop()
		jobs := time.NewTicker(serviceJobInterval)
		defer jobs.Stop()
		s.runServicePlaneRecovery(ctx, resolve, ticker.C, jobs.C)
	}()
}

// runServicePlaneRecovery recovers once, then once per tick, and reconciles
// the node's job instances once per jobTick, until ctx is done. One loop does
// both, so two reconciles of the same instance never overlap: the second
// would find no container yet for an instance the first is launching.
func (s *Server) runServicePlaneRecovery(ctx context.Context, resolve service.ServicePlaneResolver, tick, jobTick <-chan time.Time) {
	s.recoverServicePlane(ctx, resolve)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			s.recoverServicePlane(ctx, resolve)
		case <-jobTick:
			s.reconcileServiceJobs(ctx, resolve)
		}
	}
}

// reconcileServiceJobs runs one reconcile of the node's job instances. A
// plane that cannot be built is reported by the recovery tick, not here; a
// failed reconcile is logged and the next tick retries it.
func (s *Server) reconcileServiceJobs(ctx context.Context, resolve service.ServicePlaneResolver) {
	plane, err := resolve(ctx)
	if err != nil {
		return
	}
	if err := plane.ReconcileJobs(ctx); err != nil {
		s.logger.WithError(err).Warn("service plane: job instances not all reconciled")
	}
}

// recoverServicePlane runs one recovery. A failure is logged; the next tick
// retries it. It also renews the registry name of every running service,
// re-registering one whose lease expired, starts the probes of this node's
// running instances that have none, and then lets the leader take over the
// rollouts in flight.
func (s *Server) recoverServicePlane(ctx context.Context, resolve service.ServicePlaneResolver) {
	plane, err := resolve(ctx)
	if err != nil {
		if !errors.Is(err, errServicePlaneStore) && !errors.Is(err, errServicePlaneGrants) {
			s.logger.WithError(err).Warn("service plane: recovery could not build the plane")
		}
		return
	}
	recovered, err := plane.Recover(ctx)
	if err != nil {
		s.logger.WithError(err).Warn("service plane: abandoned claims not all recovered")
	}
	for _, svc := range recovered {
		s.logger.Infof("service plane: recovered %s/%s halted: %s", svc.Tenant, svc.Name, svc.Reason)
	}
	renewed, err := plane.RenewNames(ctx)
	if err != nil {
		s.logger.WithError(err).Warn("service plane: names not all renewed")
	}
	for _, svc := range renewed {
		s.logger.Infof("service plane: re-registered the name of %s/%s", svc.Tenant, svc.Name)
	}
	if err := s.serviceHealth.resume(ctx, s.serviceLauncher); err != nil {
		s.logger.WithError(err).Warn("service plane: probes not all resumed")
	}
	s.resumeServicePlaneRollouts(ctx, plane)
}

// stopServicePlaneRecovery stops the recovery loop, waits for it, and then
// ends the probes, which the loop may have started. The next recovery starts
// them again.
func (s *Server) stopServicePlaneRecovery() {
	defer s.serviceHealth.stopAll()
	if s.servicePlaneRecovery == nil {
		return
	}
	s.servicePlaneRecovery.stop()
	<-s.servicePlaneRecovery.done
	s.servicePlaneRecovery = nil
}

// registerServicesService registers the service plane's gRPC service. It is
// registered on every node, like the registry: a node with no
// ServicePlaneRuntime answers FailedPrecondition from ServicesService, so the
// gRPC surface stays symmetric with REST, QUIC, MCP and embedded.
func (s *Server) registerServicesService(grpcServer *ggrpc.Server) {
	if s.quicBaaSService == nil {
		s.logger.Info("QuicBaaS service not available, skipping ServicesService gRPC registration")
		return
	}
	grpcapi.RegisterServicesServiceServer(grpcServer, grpcapi.NewServicesServer(s.quicBaaSService.Services()))
	s.logger.Info("Registered ServicesService gRPC service")
}
