// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package server

import (
	"context"
	stderrors "errors"
	"slices"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/cas"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/prompts"
	"github.com/jeremyhahn/go-quicbaas/pkg/profile"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
)

// WithProfile returns a ServerOption that composes the engine profile p.
// Profiles register and start in the order they are given and stop in
// reverse. NewServer refuses a nil or unnamed profile and a name given twice.
//
// A profile's name is recorded in the platform store when it first starts. A
// server not composed with a recorded profile refuses to start, so compose a
// profile that is turned off too.
func WithProfile(p profile.Profile) ServerOption {
	return func(o *serverOptions) { o.profiles = append(o.profiles, p) }
}

// profileHost is the profile.Host over a server.
type profileHost struct{ s *Server }

var _ profile.Host = profileHost{}

func (h profileHost) Config() *config.Config    { return h.s.config }
func (h profileHost) Logger() *logger.Logger    { return h.s.logger }
func (h profileHost) Service() service.QuicBaaS { return h.s.quicBaaSService }

func (h profileHost) TenantStores() (qrdbsdk.TenantStoreResolver, error) {
	if h.s.currentStoreResolver() == nil {
		return nil, &profile.HostUnavailableError{Component: "tenant store resolver"}
	}
	return h.s.liveTenantStoreResolver(), nil
}

func (h profileHost) PlatformShard() (*qrdbsdk.Client, error) {
	if h.s.qrdbClient == nil {
		return nil, &profile.HostUnavailableError{Component: "platform shard"}
	}
	return h.s.qrdbClient.ForShard(qbshards.PlatformShardID)
}

func (h profileHost) GitProvisioner() *service.GitProvisioner { return h.s.gitProvisioner }
func (h profileHost) AgentDirectory() *orchestration.AgentDirectory {
	return h.s.orchAgentDirectory
}
func (h profileHost) AccountStore() orchestration.AccountStore { return h.s.orchAccountStore }
func (h profileHost) JobLeases() (orchestration.JobLeaseStore, time.Duration) {
	return h.s.orchJobLeaseStore, h.s.orchLeaseTTL
}
func (h profileHost) PromptResolver() (*prompts.Resolver, error) { return h.s.promptResolver() }
func (h profileHost) SocketsRoot() (string, error)               { return h.s.socketsRoot() }
func (h profileHost) AuditLogger() iam.AuditLogger               { return h.s.auditLoggerForStores() }

func (h profileHost) PlatformTransactor() (cas.Transactor, error) {
	shard, err := h.PlatformShard()
	if err != nil {
		return nil, err
	}
	return h.s.sdlcTransactor(shard)
}

func (h profileHost) ExecutionGuard() (orchestration.ExecutionGuard, error) {
	return h.s.executionGuard()
}
func (h profileHost) TaskStore() orchestration.TaskStore { return h.s.orchTaskStore }
func (h profileHost) TenantBarrier() service.TenantBarrierServicer {
	return h.s.buildTenantBarrierService()
}

func (h profileHost) Tenants() orchestration.TenantLister {
	if h.s.iamComponents == nil || h.s.iamComponents.GetTenantManager() == nil {
		return nil
	}
	return &iamTenantLister{tenants: h.s.iamComponents.GetTenantManager()}
}

func (h profileHost) NudgeProject(ctx context.Context, tenantID, projectID string) error {
	return h.s.NudgeProject(ctx, tenantID, projectID)
}
func (h profileHost) NodeName() string { return h.s.nodeName() }
func (h profileHost) ContainerRuntime() *orchestration.ExecContainerRuntime {
	return h.s.orchContainerRuntime
}
func (h profileHost) FleetRegistry() orchestration.FleetRegistry { return h.s.fleetRegistry }

// enabledProfiles is the composed profiles this node's configuration turns on.
func (s *Server) enabledProfiles() []profile.Profile {
	var enabled []profile.Profile
	for _, p := range s.opts.profiles {
		if p.Enabled(s.config) {
			enabled = append(enabled, p)
		}
	}
	return enabled
}

// profileRecords opens the records of the profiles that have started on this
// platform store.
func (s *Server) profileRecords() (*profile.Records, error) {
	shard, err := profileHost{s}.PlatformShard()
	if err != nil {
		return nil, err
	}
	return profile.NewRecords(shard.KVStore())
}

// checkRecordedProfiles refuses the start of a server not composed with every
// profile the platform store records, and of one that cannot read the
// records. A server with no qrdb client has no platform store and so no
// records. The records are the server's own, so it reads them as its own
// principal.
func (s *Server) checkRecordedProfiles(ctx context.Context) error {
	if s.qrdbClient == nil {
		return nil
	}
	records, err := s.profileRecords()
	if err != nil {
		return err
	}
	composed := make([]string, 0, len(s.opts.profiles))
	for _, p := range s.opts.profiles {
		composed = append(composed, p.Name())
	}
	own, err := bindCallContext(ctx, s.qrdbServiceContext)
	if err != nil {
		return err
	}
	return records.CheckComposed(own, composed)
}

// startProfile records p and starts it. The record is written first, so a
// profile that has written anything is always recorded. The server writes it as
// its own principal; the profile starts on the context it was given.
func (s *Server) startProfile(ctx context.Context, p profile.Profile) error {
	records, err := s.profileRecords()
	if err != nil {
		return &profile.StartError{Profile: p.Name(), Component: "records", Cause: err}
	}
	own, err := bindCallContext(ctx, s.qrdbServiceContext)
	if err != nil {
		return &profile.StartError{Profile: p.Name(), Component: "records", Cause: err}
	}
	if err := records.Add(own, p.Name()); err != nil {
		return err
	}
	s.startedProfiles = append(s.startedProfiles, p)
	if err := p.Start(ctx, profileHost{s}); err != nil {
		return &profile.StartError{Profile: p.Name(), Component: "start", Cause: err}
	}
	return nil
}

// stopProfiles stops every profile whose start was tried, the last first.
func (s *Server) stopProfiles() {
	for _, p := range slices.Backward(s.startedProfiles) {
		p.Stop()
	}
	s.startedProfiles = nil
}

// registerProfileWorkflows registers the enabled profiles' workflow
// definitions their tenants do not hold yet. loadErr is why the stored
// definitions could not be read: registering over definitions this node
// cannot see could replace an operator's, so it refuses instead.
func (s *Server) registerProfileWorkflows(loader *orchestration.WorkflowLoader, loadErr error) error {
	for _, p := range s.enabledProfiles() {
		for _, def := range p.Workflows() {
			if err := registerMissingWorkflow(loader, loadErr, def); err != nil {
				return &profile.StartError{Profile: p.Name(), Component: "workflow definitions", Cause: err}
			}
		}
	}
	return nil
}

func registerMissingWorkflow(loader *orchestration.WorkflowLoader, loadErr error, def *orchestration.WorkflowDefinition) error {
	if loadErr != nil {
		return loadErr
	}
	if def == nil {
		return &orchestration.WorkflowValidationError{Field: "workflow", Message: "a workflow definition is required"}
	}
	_, err := loader.Get(def.TenantID, def.Name)
	var missing *orchestration.WorkflowNotFoundError
	if !stderrors.As(err, &missing) {
		return err
	}
	own := *def
	return loader.Register(def.TenantID, &own)
}

// accountProviders is the account providers the enabled profiles add and the
// ones the operator configured. An operator's entry replaces a profile's.
func (s *Server) accountProviders() []orchestration.ProviderDescriptor {
	configured := accountProviderDescriptors(s.config.Orchestration.AccountProviders)
	var providers []orchestration.ProviderDescriptor
	for _, p := range s.enabledProfiles() {
		for _, added := range p.AccountProviders() {
			if !slices.ContainsFunc(configured, func(c orchestration.ProviderDescriptor) bool { return c.Provider == added.Provider }) {
				providers = append(providers, added)
			}
		}
	}
	return append(providers, configured...)
}
