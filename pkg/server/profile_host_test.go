//go:build !integration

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
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/cache"
	"github.com/jeremyhahn/go-quicbaas/pkg/cas"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/profile"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// fakeProfile is an engine profile that logs its starts and stops.
type fakeProfile struct {
	name      string
	on        bool
	workflows []*orchestration.WorkflowDefinition
	providers []orchestration.ProviderDescriptor
	checker   service.ProjectInUseChecker
	checkErr  error
	modules   []qrdbsdk.ServiceModule
	startErr  error
	log       *[]string
}

func (p *fakeProfile) Name() string                                         { return p.name }
func (p *fakeProfile) Enabled(*config.Config) bool                          { return p.on }
func (p *fakeProfile) Registrations() profile.Registrations                 { return profile.Registrations{} }
func (p *fakeProfile) Workflows() []*orchestration.WorkflowDefinition       { return p.workflows }
func (p *fakeProfile) AccountProviders() []orchestration.ProviderDescriptor { return p.providers }
func (p *fakeProfile) Modules() []qrdbsdk.ServiceModule                     { return p.modules }

func (p *fakeProfile) InUseChecker(profile.Host) (service.ProjectInUseChecker, error) {
	return p.checker, p.checkErr
}

func (p *fakeProfile) Start(context.Context, profile.Host) error {
	*p.log = append(*p.log, "start "+p.name)
	return p.startErr
}

func (p *fakeProfile) Stop() { *p.log = append(*p.log, "stop "+p.name) }

// busyChecker says every project is in use.
type busyChecker struct{}

func (busyChecker) ProjectInUse(context.Context, string, string) (bool, error) { return true, nil }

func withProfiles(profiles ...profile.Profile) serverOptions {
	return serverOptions{profiles: profiles}
}

// serverWithPlatformStore is a server over a running node, with the client
// startService gives it.
func serverWithPlatformStore(t *testing.T) *Server {
	t.Helper()
	srv := serverReadyForIAMInit(t)
	srv.qrdbClient = newNodeBackedShardedClient(srv.getQRDBNode())
	return srv
}

func TestWithProfile_RefusesDuplicateAndNil(t *testing.T) {
	var none *fakeProfile
	var nilProfile *profile.NilProfileError
	_, err := NewServer(config.Default(), WithProfile(&fakeProfile{name: "a"}), WithProfile(nil))
	require.ErrorAs(t, err, &nilProfile)
	require.Equal(t, 1, nilProfile.Index)
	_, err = NewServer(config.Default(), WithProfile(none))
	require.ErrorAs(t, err, &nilProfile)

	var unnamed *profile.NameRequiredError
	_, err = NewServer(config.Default(), WithProfile(&fakeProfile{}))
	require.ErrorAs(t, err, &unnamed)

	var duplicate *profile.DuplicateProfileError
	_, err = NewServer(config.Default(), WithProfile(&fakeProfile{name: "a"}), WithProfile(&fakeProfile{name: "a"}))
	require.ErrorAs(t, err, &duplicate)
	require.Equal(t, "a", duplicate.Profile)
}

// TestWithProfile_MountsItsModules: a profile's modules go through the same
// checks and the same mount as a host's.
func TestWithProfile_MountsItsModules(t *testing.T) {
	var nilModule *NilHostModuleError
	_, err := NewServer(config.Default(), WithProfile(&fakeProfile{name: "a", modules: []qrdbsdk.ServiceModule{nil}}))
	require.ErrorAs(t, err, &nilModule)
}

// TestNewServer_RecordedProfileNotComposedRefusesStart: once a profile has
// started on a store, a server without it does not serve that store, and a
// server with it turned off does.
func TestNewServer_RecordedProfileNotComposedRefusesStart(t *testing.T) {
	saveAndRestoreLifecycleSeams(t)
	stubIAMSeam()
	started := func(opts serverOptions) *Server {
		var log []string
		srv := serverWithPlatformStore(t)
		require.NoError(t, srv.startProfile(context.Background(), &fakeProfile{name: "past", log: &log}))
		srv.opts = opts
		return srv
	}

	srv := started(serverOptions{})
	var missing *profile.ProfileNotComposedError
	require.ErrorAs(t, srv.startService(), &missing)
	require.Equal(t, []string{"past"}, missing.Profiles)
	require.Nil(t, srv.quicBaaSService, "a refused server must not publish its facade")

	require.NoError(t, started(withProfiles(&fakeProfile{name: "past"})).startService())
}

// TestStartService_RefusedStartIsTheRefusalItself: a refused start whose
// teardown succeeds returns the refusal as it is, so a caller's type switch
// sees it.
func TestStartService_RefusedStartIsTheRefusalItself(t *testing.T) {
	saveAndRestoreLifecycleSeams(t)
	stubIAMSeam()
	var log []string
	srv := serverWithPlatformStore(t)
	require.NoError(t, srv.startProfile(context.Background(), &fakeProfile{name: "past", log: &log}))

	switch err := srv.startService().(type) {
	case *profile.ProfileNotComposedError:
		require.Equal(t, []string{"past"}, err.Profiles)
	default:
		t.Fatalf("the refusal has type %T, want *profile.ProfileNotComposedError: %v", err, err)
	}
}

// unclosableL2 is an L2 cache whose Close fails; it counts the calls.
type unclosableL2 struct {
	*cache.MockL2Cache
	err    error
	closes int
}

func (c *unclosableL2) Close() error {
	c.closes++
	return c.err
}

// TestStartService_RefusedStartReportsAFailedClose: a refused start closes
// the service it built once, and a failure of that close is reported next to
// the refusal, not in place of it.
func TestStartService_RefusedStartReportsAFailedClose(t *testing.T) {
	saveAndRestoreLifecycleSeams(t)
	stubIAMSeam()
	l2 := &unclosableL2{MockL2Cache: cache.NewMockL2Cache(), err: errors.New("l2 close failed")}
	seamMu.Lock()
	newCacheManagerFn = func(cfg cache.Config, log interfaces.Logger) (*cache.CacheManager, error) {
		cfg.L2Cache = l2
		cfg.WritePolicy = cache.WriteThroughSync
		return cache.NewManager(cfg, log)
	}
	seamMu.Unlock()

	var log []string
	srv := serverWithPlatformStore(t)
	require.NoError(t, srv.startProfile(context.Background(), &fakeProfile{name: "past", log: &log}))

	err := srv.startService()
	var missing *profile.ProfileNotComposedError
	require.ErrorAs(t, err, &missing)
	var unclosed *api.ShutdownError
	require.ErrorAs(t, err, &unclosed)
	require.Contains(t, unclosed.Error(), l2.err.Error())
	require.Equal(t, 1, l2.closes)
	require.Nil(t, srv.quicBaaSService, "a refused server must not publish its facade")
	require.Nil(t, srv.cacheManager, "Shutdown would close the cache manager a second time")
}

func TestCheckRecordedProfiles_NoStoreRecordsNothing(t *testing.T) {
	require.NoError(t, (&Server{}).checkRecordedProfiles(context.Background()))
}

func TestCheckRecordedProfiles_AnUnreachableStoreRefuses(t *testing.T) {
	require.Error(t, (&Server{qrdbClient: &ShardedClient{}}).checkRecordedProfiles(context.Background()))
}

// TestStartProfile_RecordsFirstAndStopsInReverse: a profile whose start
// failed is recorded and stopped too, since it may have written something.
func TestStartProfile_RecordsFirstAndStopsInReverse(t *testing.T) {
	ctx := context.Background()
	srv := serverWithPlatformStore(t)
	var log []string
	cause := errors.New("no engine")
	require.NoError(t, srv.startProfile(ctx, &fakeProfile{name: "a", log: &log}))
	err := srv.startProfile(ctx, &fakeProfile{name: "b", log: &log, startErr: cause})
	var refused *profile.StartError
	require.ErrorAs(t, err, &refused)
	require.Equal(t, "b", refused.Profile)
	require.ErrorIs(t, err, cause)

	records, err := srv.profileRecords()
	require.NoError(t, err)
	names, err := records.Names(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b"}, names)

	srv.stopProfiles()
	srv.stopProfiles()
	require.Equal(t, []string{"start a", "start b", "stop b", "stop a"}, log)
}

func TestStartProfile_WithoutARecordDoesNotStart(t *testing.T) {
	var log []string
	err := (&Server{}).startProfile(context.Background(), &fakeProfile{name: "a", log: &log})
	var unavailable *profile.HostUnavailableError
	require.ErrorAs(t, err, &unavailable)
	require.Empty(t, log)
}

func TestWireProjectBindings_ProfileChecker(t *testing.T) {
	facade := &bindingReaderRecorder{}
	busy := &fakeProfile{name: "busy", checker: busyChecker{}}
	s := &Server{opts: withProfiles(&fakeProfile{name: "none"}, busy)}
	require.NoError(t, s.wireProjectBindings(facade))
	require.Equal(t, busyChecker{}, facade.reader, "a disabled profile's checker is served")

	facade = &bindingReaderRecorder{}
	s.opts = withProfiles(busy, &fakeProfile{name: "second", checker: busyChecker{}})
	var conflict *profile.InUseCheckerConflictError
	require.ErrorAs(t, s.wireProjectBindings(facade), &conflict)
	require.Equal(t, []string{"busy", "second"}, conflict.Owners)

	cause := errors.New("no records")
	s.opts = withProfiles(&fakeProfile{name: "broken", checkErr: cause})
	require.ErrorIs(t, s.wireProjectBindings(facade), cause)
	require.Zero(t, facade.calls)
}

func TestRegisterProfileWorkflows(t *testing.T) {
	declared := func() *orchestration.WorkflowDefinition {
		return &orchestration.WorkflowDefinition{
			TenantID: "acme", Name: "deliver", Description: "the profile's",
			Mode:   orchestration.WorkflowModeAutonomous,
			Agents: []orchestration.AgentRoleSpec{{Role: "lead", Backend: "claude-code"}},
		}
	}
	server := func(on bool, def *orchestration.WorkflowDefinition) *Server {
		return &Server{opts: withProfiles(&fakeProfile{name: "a", on: on, workflows: []*orchestration.WorkflowDefinition{def}})}
	}

	loader := orchestration.NewWorkflowLoader()
	require.NoError(t, server(false, declared()).registerProfileWorkflows(loader, nil))
	require.Empty(t, loader.List("acme"), "a disabled profile registers nothing")
	require.NoError(t, server(true, declared()).registerProfileWorkflows(loader, nil))
	require.Equal(t, []string{"deliver"}, loader.List("acme"))

	edited := declared()
	edited.Description = "the operator's"
	require.NoError(t, loader.Update("acme", edited))
	require.NoError(t, server(true, declared()).registerProfileWorkflows(loader, nil))
	held, err := loader.Get("acme", "deliver")
	require.NoError(t, err)
	require.Equal(t, "the operator's", held.Description)

	unread := errors.New("store unread")
	require.ErrorIs(t, server(true, declared()).registerProfileWorkflows(loader, unread), unread)
	var invalid *orchestration.WorkflowValidationError
	require.ErrorAs(t, server(true, nil).registerProfileWorkflows(loader, nil), &invalid)
	homeless := declared()
	homeless.TenantID = ""
	require.ErrorAs(t, server(true, homeless).registerProfileWorkflows(loader, nil), &invalid)
}

func TestAccountProviders_TheOperatorsEntryWins(t *testing.T) {
	cfg := &config.Config{}
	cfg.Orchestration.AccountProviders = []config.AccountProviderConfig{{Name: "both", DisplayName: "operator"}}
	added := []orchestration.ProviderDescriptor{{Provider: "both", DisplayName: "profile"}, {Provider: "new"}}
	s := &Server{config: cfg, opts: withProfiles(
		&fakeProfile{name: "a", on: true, providers: added},
		&fakeProfile{name: "off", providers: []orchestration.ProviderDescriptor{{Provider: "off"}}},
	)}
	got := map[orchestration.AccountProvider]string{}
	for _, d := range s.accountProviders() {
		got[d.Provider] = d.DisplayName
	}
	require.Equal(t, map[orchestration.AccountProvider]string{"both": "operator", "new": ""}, got)
}

func TestProfileHost_RefusesWhatTheNodeDoesNotHave(t *testing.T) {
	var unavailable *profile.HostUnavailableError
	_, err := profileHost{&Server{}}.TenantStores()
	require.ErrorAs(t, err, &unavailable)
	_, err = profileHost{&Server{}}.PlatformShard()
	require.ErrorAs(t, err, &unavailable)

	srv := serverWithPlatformStore(t)
	stores, err := profileHost{srv}.TenantStores()
	require.NoError(t, err)
	require.NotNil(t, stores)
	shard, err := profileHost{srv}.PlatformShard()
	require.NoError(t, err)
	require.NotNil(t, shard)
}

// TestProfileHost_AnswersNilForWhatTheNodeDoesNotHave: an accessor of an
// absent part answers a bare nil, which a profile's own nil check sees. A nil
// pointer in the interface would pass that check.
func TestProfileHost_AnswersNilForWhatTheNodeDoesNotHave(t *testing.T) {
	srv := &Server{config: config.DefaultConfig(), logger: buildTestLogger(t)}
	host := profileHost{srv}
	require.True(t, host.TaskStore() == nil)
	require.True(t, host.TenantBarrier() == nil)
	require.True(t, host.Tenants() == nil)
	require.True(t, host.FleetRegistry() == nil)
	require.Nil(t, host.ContainerRuntime())

	srv.iamComponents = &iamComponents{}
	require.True(t, host.Tenants() == nil, "IAM without a tenant manager lists no tenants")

	var unavailable *profile.HostUnavailableError
	_, err := host.PlatformTransactor()
	require.ErrorAs(t, err, &unavailable)
	var notRunning *orchestration.TaskSourcePollerConfigError
	require.ErrorAs(t, host.NudgeProject(context.Background(), "acme", "web"), &notRunning)
}

func TestProfileHost_AnswersTheServersOwn(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Raft.NodeID = 7
	tasks := orchestration.NewInMemoryTaskStore()
	fleet := orchestration.NewInMemoryFleetRegistry()
	engine := &orchestration.ExecContainerRuntime{}
	host := profileHost{&Server{
		config:               cfg,
		logger:               buildTestLogger(t),
		orchTaskStore:        tasks,
		fleetRegistry:        fleet,
		orchContainerRuntime: engine,
		iamComponents:        &iamComponents{tenantManager: catalogTenantManager{}},
	}}
	require.Same(t, tasks, host.TaskStore())
	require.Same(t, fleet, host.FleetRegistry())
	require.Same(t, engine, host.ContainerRuntime())
	require.Equal(t, "quicbaasd-node-7", host.NodeName())
	require.Equal(t, &iamTenantLister{tenants: catalogTenantManager{}}, host.Tenants())

	guard, err := host.ExecutionGuard()
	require.NoError(t, err)
	var refused *orchestration.CommandRefusedError
	require.ErrorAs(t, guard.CheckCommand("tests pass", "make test"), &refused)
}

func TestProfileHost_PlatformTransactorOnASingleNode(t *testing.T) {
	transactor, err := profileHost{serverWithPlatformStore(t)}.PlatformTransactor()
	require.NoError(t, err)
	require.IsType(t, &cas.LocalTransactor{}, transactor)
}

// TestOrchestrationStartup_ProfileOrder: enabled profiles register before the
// engine starts, and start after the embedded agent and before the recovery
// of interrupted jobs, each in composition order.
func TestOrchestrationStartup_ProfileOrder(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	cfg.Orchestration.Enabled = true
	cfg.Server.EmbeddedFleetNode.Enabled = true
	opts := withProfiles(&fakeProfile{name: "b", on: true}, &fakeProfile{name: "off"}, &fakeProfile{name: "a", on: true})
	var got []string
	for _, step := range (&Server{config: cfg, opts: opts}).orchestrationStartup() {
		got = append(got, step.name)
	}
	want := []string{
		startupRegisterProfile + ":b", startupRegisterProfile + ":a",
		startupOrchestration, startupEmbeddedFleetNode,
		startupProfile + ":b", startupProfile + ":a",
		startupRecoverJobs, startupTaskDispatcher,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("startup order = %v, want %v", got, want)
	}
}
