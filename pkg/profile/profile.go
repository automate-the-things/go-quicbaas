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

package profile

import (
	"context"
	"reflect"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/cas"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/container/execruntime"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/prompts"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// Profile is one engine profile a server is composed with (engine-profiles
// R1). The server calls InUseChecker and Modules on every composed profile,
// and everything else only on an enabled one.
type Profile interface {
	// Name identifies the profile among those composed on a server and in the
	// platform store's records. It must never change once the profile has
	// started somewhere.
	Name() string

	// Enabled reports whether cfg turns the profile on for this node.
	Enabled(cfg *config.Config) bool

	// Registrations is what the profile adds to the engine's registries. It
	// is registered once per process, before the engine starts.
	Registrations() Registrations

	// Workflows are the workflow definitions the profile needs, each naming
	// its TenantID. One the tenant already holds is left as it is.
	Workflows() []*orchestration.WorkflowDefinition

	// AccountProviders are the pooled-account providers the profile adds.
	// The operator's orchestration.account_providers win over them.
	AccountProviders() []orchestration.ProviderDescriptor

	// InUseChecker is the checker a project delete consults, or nil when no
	// project can be in use by the profile. It is served on a node where the
	// profile is disabled too, because what the profile holds outlives it.
	InUseChecker(host Host) (service.ProjectInUseChecker, error)

	// Modules are the capability modules the profile serves. They are mounted
	// on the node whether or not the profile is enabled.
	Modules() []qrdbsdk.ServiceModule

	// Start runs the profile over the started engine, before interrupted jobs
	// are recovered. An error stops the server's start.
	Start(ctx context.Context, host Host) error

	// Stop ends what Start began, before the engine and its stores stop. It
	// is also called after a Start that failed.
	Stop()
}

// Host is the engine as a profile sees it. The orchestration accessors answer
// nil until the engine has started, so InUseChecker may use only the
// configuration, the logger and the tenant stores.
type Host interface {
	// Config is the node's configuration. A profile never changes it.
	Config() *config.Config
	Logger() *logger.Logger
	Service() service.QuicBaaS

	// TenantStores routes each tenant's records to its own keyspace. It
	// refuses with *HostUnavailableError on a node that has no such router.
	TenantStores() (qrdbsdk.TenantStoreResolver, error)

	// PlatformShard is the client of the shard platform records live on. It
	// refuses with *HostUnavailableError on a node without one.
	PlatformShard() (*qrdbsdk.Client, error)

	GitProvisioner() *service.GitProvisioner
	AgentDirectory() *orchestration.AgentDirectory
	AccountStore() orchestration.AccountStore

	// JobLeases is the engine's job lease store and the TTL of its leases.
	JobLeases() (orchestration.JobLeaseStore, time.Duration)
	PromptResolver() (*prompts.Resolver, error)

	// SocketsRoot is the directory this daemon's agent sockets live under.
	SocketsRoot() (string, error)

	// AuditLogger is the platform audit logger, or nil until IAM has
	// published it. Ask on every event; do not keep the answer.
	AuditLogger() iam.AuditLogger

	// PlatformTransactor decides guarded writes on the platform shard. It
	// refuses with *HostUnavailableError on a node without that shard.
	PlatformTransactor() (cas.Transactor, error)

	// ExecutionGuard admits the verification commands the node allows.
	ExecutionGuard() (orchestration.ExecutionGuard, error)

	// TaskStore is the engine's task store, or nil on a node without one.
	TaskStore() orchestration.TaskStore

	// TenantBarrier is the tenant barrier facade, or nil until the node's
	// tenant service answers.
	TenantBarrier() service.TenantBarrierServicer

	// Tenants lists the node's tenants. It is nil without a tenant manager.
	Tenants() orchestration.TenantLister

	// NudgeProject sweeps one project's task sources and queue now.
	NudgeProject(ctx context.Context, tenantID, projectID string) error

	// NodeName is the name this node writes into shared records.
	NodeName() string

	// ContainerRuntime builds and pushes images. It is nil on a node with no
	// container engine.
	ContainerRuntime() *execruntime.ExecContainerRuntime

	// FleetRegistry is the registry of the fleet's nodes, or nil on a node
	// without one.
	FleetRegistry() fleetregistry.FleetRegistry
}

// Validate refuses a nil or unnamed profile and two profiles of one name.
func Validate(profiles []Profile) error {
	seen := make(map[string]struct{}, len(profiles))
	for i, p := range profiles {
		if isNil(p) {
			return &NilProfileError{Index: i}
		}
		name := p.Name()
		if name == "" {
			return &NameRequiredError{}
		}
		if _, dup := seen[name]; dup {
			return &DuplicateProfileError{Profile: name}
		}
		seen[name] = struct{}{}
	}
	return nil
}

// isNil also sees a nil pointer held in the interface.
func isNil(p Profile) bool {
	if p == nil {
		return true
	}
	v := reflect.ValueOf(p)
	return v.Kind() == reflect.Pointer && v.IsNil()
}
