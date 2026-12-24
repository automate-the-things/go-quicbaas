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

// Package service provides the unified service facade for QuicBaaS.
package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/lease"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/metrics"
)

const (
	// RolePrefix is the storage key prefix for credential roles.
	RolePrefix = "/_roles/"

	// CredentialPrefix is the storage key prefix for generated credentials.
	CredentialPrefix = "/_credentials/"

	// MintCleanupPrefix keys the durable cleanup record of a minted
	// credential whose lease could not be created. The record is deleted
	// only once the material is revoked; a leftover is retried at boot.
	MintCleanupPrefix = "/_mint_cleanup/"

	// MintedNamePrefix keys the permanent marker of a credential ID this
	// service minted under. It is written before the issuance record and
	// never deleted, so a destroyed credential's name is never answered as
	// one stored by hand: the direct credential API keeps refusing to write
	// it, and a revoke whose delete by name lands late, after every record
	// of the credential is gone, can never reach a replacement.
	MintedNamePrefix = "/_minted_names/"

	// leaseMetaRole, leaseMetaCredentialID and leaseMetaGenerator are the
	// metadata keys GenerateCredential writes on a credential's lease.
	//
	// They are what makes the lease the ONLY handle a caller needs: revocation
	// reads the credential and its generator back off the lease rather than
	// requiring a second index (see destroyLeasedCredential). Every one of them
	// is an identifier; no credential data is ever written to a lease.
	leaseMetaRole = "role"
	// #nosec G101 -- the value is a metadata KEY NAME. It is the string a lease's
	// Metadata map is indexed by; no credential is stored in this file, and the
	// only thing this constant can unlock is a map lookup.
	leaseMetaCredentialID = "credential_id"
	leaseMetaGenerator    = "generator"
	// leaseMetaTenantID is the tenant the credential was generated in. The
	// reaper runs with no request context, so expiry teardown reads the
	// tenant from here.
	leaseMetaTenantID = "tenant_id"

	// MinRoleTTL is the minimum allowed default TTL for a role.
	MinRoleTTL = 1 * time.Minute

	// MaxRoleTTL is the maximum allowed TTL for a role.
	MaxRoleTTL = 365 * 24 * time.Hour
)

// dynamicSecretsHandler is the concrete implementation of dynamicSecretsHandler.
type dynamicSecretsHandler struct {
	store           interfaces.KVStore
	leaseManager    lease.LeaseManager
	generatorReg    *credentials.GeneratorRegistry
	logger          interfaces.Logger
	metrics         *dynamicSecretsMetrics
	mu              sync.RWMutex
	credentialRoles map[string]*credentials.Role

	// pendingMintGrace is how long the mint-cleanup retry leaves an issuance
	// record alone after its reservation, so it never revokes material an
	// issuance still in flight is about to lease. It also bounds the
	// generator's mint: an issuer's Generate runs under this deadline, so no
	// material write of a reservation outlives its grace for long.
	pendingMintGrace time.Duration

	// cancelledMintRetention is how long a cancelled issuance record (one the
	// cleanup claimed from pending, with no credential record) is kept after
	// its cancellation. While it is kept, reads of the name are refused and
	// every cleanup pass revokes the name again, so a material write still in
	// flight when the cleanup claimed it is revoked when it lands.
	cancelledMintRetention time.Duration
}

// dynamicSecretsMetrics tracks dynamic secrets operations.
type dynamicSecretsMetrics struct {
	rolesCreated         *metrics.CounterVec
	credentialsGenerated *metrics.CounterVec
	leasesRenewed        *metrics.CounterVec
	leasesRevoked        *metrics.CounterVec
	activeCredentials    *metrics.Gauge
	opDuration           *metrics.HistogramVec
}

// DynamicSecretsConfig contains configuration for the dynamic secrets service.
type DynamicSecretsConfig struct {
	// Store is the durable key-value store roles and credentials live in.
	//
	// It is the embedded qrdb node's KV in BaaS mode — the same interface
	// every other quicbaas component persists through — so a role survives a
	// restart and is encrypted at rest by the storage barrier. See
	// pkg/lease/manager.go for why this is not pkg/storage.Storage.
	Store interfaces.KVStore

	// LeaseManager manages credential leases.
	LeaseManager lease.LeaseManager

	// GeneratorRegistry contains registered credential generators.
	GeneratorRegistry *credentials.GeneratorRegistry

	// Logger for operation logging.
	Logger interfaces.Logger
}

// NewDynamicSecretsHandler creates a new dynamic secrets service implementation.
func NewDynamicSecretsHandler(ctx context.Context, config *DynamicSecretsConfig) (*dynamicSecretsHandler, error) {
	if config == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "NewDynamicSecretsHandler",
			Err:  stderrors.New("config cannot be nil"),
		}
	}

	if config.Store == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "NewDynamicSecretsHandler",
			Err:  stderrors.New("store cannot be nil"),
		}
	}

	if config.LeaseManager == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "NewDynamicSecretsHandler",
			Err:  stderrors.New("lease manager cannot be nil"),
		}
	}

	if config.GeneratorRegistry == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "NewDynamicSecretsHandler",
			Err:  stderrors.New("generator registry cannot be nil"),
		}
	}

	if config.Logger == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "NewDynamicSecretsHandler",
			Err:  stderrors.New("logger cannot be nil"),
		}
	}

	svc := &dynamicSecretsHandler{
		store:                  config.Store,
		leaseManager:           config.LeaseManager,
		generatorReg:           config.GeneratorRegistry,
		logger:                 config.Logger.WithField("component", "dynamic_secrets_service"),
		credentialRoles:        make(map[string]*credentials.Role),
		pendingMintGrace:       defaultPendingMintGrace,
		cancelledMintRetention: defaultCancelledMintRetention,
	}

	svc.initMetrics()

	// Load existing roles from storage
	if err := svc.loadRoles(ctx); err != nil {
		return nil, err
	}

	// Minted material a crash or a failed revoke left without a lease is
	// retried now. This boot pass has no tenant, so it covers the system
	// store only; a tenant's records are retried by RetryTenantMintCleanups
	// on the server's per-tenant reaper tick (and once when it starts). A
	// failure here must not stop the server: the record stays for that tick.
	if n, err := svc.RetryMintCleanups(ctx); err != nil {
		svc.logger.WithError(err).Warn("Some minted credentials awaiting cleanup could not be revoked")
	} else if n > 0 {
		svc.logger.WithField("count", n).Info("Revoked minted credentials left awaiting cleanup")
	}

	// Expiry reaches the material: a lease manager that offers an expire
	// hook tears down an expired lease's credential before tombstoning it.
	if hs, ok := config.LeaseManager.(interface{ SetExpireHook(lease.ExpireHook) }); ok {
		hs.SetExpireHook(svc.destroyExpiredCredential)
	}

	svc.logger.Info("Dynamic secrets service initialized")

	return svc, nil
}

// initMetrics initializes Prometheus metrics for dynamic secrets operations.
func (s *dynamicSecretsHandler) initMetrics() {
	s.metrics = &dynamicSecretsMetrics{
		rolesCreated: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "dynamic_secrets",
			Name:      "roles_created_total",
			Help:      "Total number of credential roles created",
		}, []string{"generator_type", "status"}),

		credentialsGenerated: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "dynamic_secrets",
			Name:      "credentials_generated_total",
			Help:      "Total number of credentials generated",
		}, []string{"generator_type", "status"}),

		leasesRenewed: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "dynamic_secrets",
			Name:      "leases_renewed_total",
			Help:      "Total number of credential leases renewed",
		}, []string{"status"}),

		leasesRevoked: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "dynamic_secrets",
			Name:      "leases_revoked_total",
			Help:      "Total number of credential leases revoked",
		}, []string{"status"}),

		activeCredentials: metrics.NewGauge(metrics.GaugeOpts{
			Namespace: "quicbaas",
			Subsystem: "dynamic_secrets",
			Name:      "active_credentials",
			Help:      "Current number of active credentials",
		}),

		opDuration: metrics.NewHistogramVec(metrics.HistogramOpts{
			Namespace: "quicbaas",
			Subsystem: "dynamic_secrets",
			Name:      "operation_duration_seconds",
			Help:      "Duration of dynamic secrets operations",
			Buckets:   []float64{.01, .05, .1, .25, .5, 1, 2.5, 5, 10},
		}, []string{"operation"}),
	}
}

// loadRoles loads existing roles from storage into memory.
func (s *dynamicSecretsHandler) loadRoles(ctx context.Context) error {
	count := 0
	err := s.store.Scan(ctx, RolePrefix, func(key string, value []byte) error {
		role := &credentials.Role{}
		if err := json.Unmarshal(value, role); err != nil {
			// One undecodable role must not stop the service from starting:
			// the others are still serviceable and the operator needs the
			// server up to repair the broken one.
			s.logger.WithError(err).Warn("Failed to unmarshal role")
			return nil
		}

		s.credentialRoles[roleCacheKey(ctx, role.Name)] = role
		count++
		return nil
	})
	if err != nil {
		return api.NewStorageOperationError("dynamicSecretsHandler.loadRoles", "scan roles", err)
	}

	s.logger.WithField("count", count).Info("Loaded credential roles")
	return nil
}

// CreateRole creates a new credential generation role.
func (s *dynamicSecretsHandler) CreateRole(ctx context.Context, req *CreateCredentialRoleRequest) (*CreateCredentialRoleResponse, error) {
	ctx, bindErr := bindCallerTenant(ctx)
	if bindErr != nil {
		return nil, bindErr
	}
	start := time.Now()
	defer func() {
		s.metrics.opDuration.With("create_role").Observe(time.Since(start).Seconds())
	}()

	if req == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "dynamicSecretsHandler.CreateRole",
			Err:  stderrors.New("request cannot be nil"),
		}
	}

	if req.Name == "" {
		s.metrics.rolesCreated.With(req.GeneratorType, "error").Inc()
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "dynamicSecretsHandler.CreateRole",
			Err:  stderrors.New("role name cannot be empty"),
		}
	}

	if req.GeneratorType == "" {
		s.metrics.rolesCreated.With(req.GeneratorType, "error").Inc()
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "dynamicSecretsHandler.CreateRole",
			Err:  stderrors.New("generator type cannot be empty"),
		}
	}

	if req.DefaultTTL < MinRoleTTL {
		s.metrics.rolesCreated.With(req.GeneratorType, "error").Inc()
		return nil, api.NewMinDurationValueError(
			"dynamicSecretsHandler.CreateRole", "default TTL", MinRoleTTL)
	}

	if req.MaxTTL > MaxRoleTTL {
		s.metrics.rolesCreated.With(req.GeneratorType, "error").Inc()
		return nil, api.NewMaxDurationValueError(
			"dynamicSecretsHandler.CreateRole", "max TTL", MaxRoleTTL)
	}

	if req.DefaultTTL > req.MaxTTL {
		s.metrics.rolesCreated.With(req.GeneratorType, "error").Inc()
		return nil, api.NewDefaultTTLExceedsMaxError("dynamicSecretsHandler.CreateRole")
	}

	if ctx.Err() != nil {
		s.metrics.rolesCreated.With(req.GeneratorType, "error").Inc()
		return nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "dynamicSecretsHandler.CreateRole",
			Err:  ctx.Err(),
		}
	}

	// Check if generator exists
	generator, err := s.generatorReg.Get(req.GeneratorType)
	if err != nil {
		s.metrics.rolesCreated.With(req.GeneratorType, "error").Inc()
		return nil, api.NewGeneratorNotFoundError("dynamicSecretsHandler.CreateRole", err)
	}

	// Validate configuration
	if err := generator.ValidateConfig(req.Config); err != nil {
		s.metrics.rolesCreated.With(req.GeneratorType, "error").Inc()
		return nil, api.NewGeneratorConfigError("dynamicSecretsHandler.CreateRole", err)
	}

	// Check if role already exists
	existing, err := s.lookupRole(ctx, req.Name)
	if err != nil {
		s.metrics.rolesCreated.With(req.GeneratorType, "error").Inc()
		return nil, err
	}

	if existing != nil {
		s.metrics.rolesCreated.With(req.GeneratorType, "error").Inc()
		return nil, api.NewAlreadyExistsError("dynamicSecretsHandler.CreateRole", "role", req.Name)
	}

	// Create role
	role := &credentials.Role{
		Name:          req.Name,
		GeneratorType: req.GeneratorType,
		Config:        req.Config,
		DefaultTTL:    req.DefaultTTL,
		MaxTTL:        req.MaxTTL,
	}

	// Persist role
	if err := s.storeRole(ctx, role); err != nil {
		s.metrics.rolesCreated.With(req.GeneratorType, "error").Inc()
		return nil, err
	}

	// Update in-memory cache
	s.mu.Lock()
	s.credentialRoles[roleCacheKey(ctx, role.Name)] = role
	s.mu.Unlock()

	s.metrics.rolesCreated.With(req.GeneratorType, "success").Inc()

	s.logger.WithFields(map[string]interface{}{
		"role":           req.Name,
		"generator_type": req.GeneratorType,
		"default_ttl":    req.DefaultTTL.String(),
		"max_ttl":        req.MaxTTL.String(),
	}).Info("Credential role created")

	return &CreateCredentialRoleResponse{
		Role:      role,
		CreatedAt: time.Now(),
	}, nil
}

// GetRole retrieves a credential generation role by name.
func (s *dynamicSecretsHandler) GetRole(ctx context.Context, req *GetCredentialRoleRequest) (*GetCredentialRoleResponse, error) {
	ctx, bindErr := bindCallerTenant(ctx)
	if bindErr != nil {
		return nil, bindErr
	}
	start := time.Now()
	defer func() {
		s.metrics.opDuration.With("get_role").Observe(time.Since(start).Seconds())
	}()

	if req == nil || req.Name == "" {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "dynamicSecretsHandler.GetRole",
			Err:  stderrors.New("role name cannot be empty"),
		}
	}

	if ctx.Err() != nil {
		return nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "dynamicSecretsHandler.GetRole",
			Err:  ctx.Err(),
		}
	}

	role, err := s.lookupRole(ctx, req.Name)
	if err != nil {
		return nil, err
	}

	if role == nil {
		return nil, api.NewNotFoundByNameError("dynamicSecretsHandler.GetRole", "role", req.Name)
	}

	return &GetCredentialRoleResponse{Role: role}, nil
}

// ListRoles returns all credential generation roles.
func (s *dynamicSecretsHandler) ListRoles(ctx context.Context, req *ListCredentialRolesRequest) (*ListCredentialRolesResponse, error) {
	ctx, bindErr := bindCallerTenant(ctx)
	if bindErr != nil {
		return nil, bindErr
	}
	start := time.Now()
	defer func() {
		s.metrics.opDuration.With("list_roles").Observe(time.Since(start).Seconds())
	}()

	if req == nil {
		req = &ListCredentialRolesRequest{}
	}

	if ctx.Err() != nil {
		return nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "dynamicSecretsHandler.ListRoles",
			Err:  ctx.Err(),
		}
	}

	// The caller's roles are the ones its tenant-scoped store holds: the
	// cache is shared by every tenant, so it is never listed directly.
	roles := make([]*credentials.Role, 0)
	err := s.store.Scan(ctx, RolePrefix, func(_ string, value []byte) error {
		role, err := decodeRole("dynamicSecretsHandler.ListRoles", value)
		if err != nil {
			s.logger.WithError(err).Warn("Failed to unmarshal role")
			return nil
		}
		// Filter by prefix if specified
		if req.Prefix != "" && !strings.HasPrefix(role.Name, req.Prefix) {
			return nil
		}
		// The durable record is the role as it is now: another node may
		// have deleted and recreated it with a different policy, so the
		// scanned record is returned and replaces the cached copy.
		key := roleCacheKey(ctx, role.Name)
		s.mu.Lock()
		s.credentialRoles[key] = role
		s.mu.Unlock()
		roles = append(roles, role)
		return nil
	})
	if err != nil {
		return nil, api.NewStorageOperationError("dynamicSecretsHandler.ListRoles", "scan roles", err)
	}

	return &ListCredentialRolesResponse{
		Roles: roles,
		Count: len(roles),
	}, nil
}

// DeleteRole removes a credential generation role.
func (s *dynamicSecretsHandler) DeleteRole(ctx context.Context, req *DeleteCredentialRoleRequest) (*DeleteCredentialRoleResponse, error) {
	ctx, bindErr := bindCallerTenant(ctx)
	if bindErr != nil {
		return nil, bindErr
	}
	start := time.Now()
	defer func() {
		s.metrics.opDuration.With("delete_role").Observe(time.Since(start).Seconds())
	}()

	if req == nil || req.Name == "" {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "dynamicSecretsHandler.DeleteRole",
			Err:  stderrors.New("role name cannot be empty"),
		}
	}

	if ctx.Err() != nil {
		return nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "dynamicSecretsHandler.DeleteRole",
			Err:  ctx.Err(),
		}
	}

	// Check if role exists
	role, err := s.lookupRole(ctx, req.Name)
	if err != nil {
		return nil, err
	}

	if role == nil {
		return nil, api.NewNotFoundByNameError("dynamicSecretsHandler.DeleteRole", "role", req.Name)
	}

	// Delete from storage
	if err := s.store.Delete(ctx, RolePrefix+req.Name); err != nil {
		return nil, api.NewOperationFailedError("delete role", err)
	}

	// Remove from in-memory cache
	s.mu.Lock()
	delete(s.credentialRoles, roleCacheKey(ctx, req.Name))
	s.mu.Unlock()

	s.logger.WithField("role", req.Name).Info("Credential role deleted")

	return &DeleteCredentialRoleResponse{DeletedAt: time.Now()}, nil
}

// GenerateCredential generates a new dynamic credential based on a role.
func (s *dynamicSecretsHandler) GenerateCredential(ctx context.Context, req *GenerateCredentialRequest) (*GenerateCredentialResponse, error) {
	ctx, bindErr := bindCallerTenant(ctx)
	if bindErr != nil {
		return nil, bindErr
	}
	start := time.Now()
	defer func() {
		s.metrics.opDuration.With("generate_credential").Observe(time.Since(start).Seconds())
	}()

	if req == nil || req.RoleName == "" {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "dynamicSecretsHandler.GenerateCredential",
			Err:  stderrors.New("role name cannot be empty"),
		}
	}

	if ctx.Err() != nil {
		return nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "dynamicSecretsHandler.GenerateCredential",
			Err:  ctx.Err(),
		}
	}

	// Get role
	role, err := s.lookupRole(ctx, req.RoleName)
	if err != nil {
		s.metrics.credentialsGenerated.With("unknown", "error").Inc()
		return nil, err
	}

	if role == nil {
		s.metrics.credentialsGenerated.With("unknown", "error").Inc()
		return nil, api.NewNotFoundByNameError("dynamicSecretsHandler.GenerateCredential", "role", req.RoleName)
	}

	// Determine TTL
	ttl := req.TTL
	if ttl == 0 {
		ttl = role.DefaultTTL
	}
	if ttl > role.MaxTTL {
		s.metrics.credentialsGenerated.With(role.GeneratorType, "error").Inc()
		return nil, api.NewTTLExceedsMaxError("dynamicSecretsHandler.GenerateCredential", ttl, role.MaxTTL)
	}
	// The lease bounds are checked BEFORE anything is minted: a TTL the lease
	// manager would refuse must never leave material behind it.
	if ttl < lease.MinLeaseTTL || ttl > lease.MaxLeaseTTL {
		s.metrics.credentialsGenerated.With(role.GeneratorType, "error").Inc()
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "dynamicSecretsHandler.GenerateCredential",
			Err:  fmt.Errorf("ttl %v is outside the lease bounds [%v, %v]", ttl, lease.MinLeaseTTL, lease.MaxLeaseTTL),
		}
	}

	// Get generator. A stored role referencing an unregistered generator is a
	// server-side configuration failure, not a client error: the request was
	// valid, so the registry's not_found classification must NOT bleed through
	// to the caller as a 404. Classify explicitly as internal.
	generator, err := s.generatorReg.Get(role.GeneratorType)
	if err != nil {
		s.metrics.credentialsGenerated.With(role.GeneratorType, "error").Inc()
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "api.get generator",
			Err:  &api.OperationFailedError{Operation: "get generator", Cause: err},
		}
	}

	// Generate credential
	// The generator sees the TTL this request is granted, not the role's
	// default, so a deadline it reports matches the lease.
	grant := *role
	grant.DefaultTTL = ttl

	// The credential ID is reserved, and a cleanup record naming it is
	// written, BEFORE anything is minted. A process that stops anywhere
	// between the mint and the end of this call leaves that record, and the
	// mint-cleanup retry revokes the material it names unless the issuance
	// completed.
	// A credential is issued only over a store that can also tear it down:
	// the issuance and its teardown are guarded by compare-and-swap, and the
	// teardown ends with a compare-and-delete of the record.
	if err := s.requireGuardedStore("dynamicSecretsHandler.GenerateCredential"); err != nil {
		s.metrics.credentialsGenerated.With(role.GeneratorType, "error").Inc()
		return nil, err
	}
	reservedID, pendingKey, pendingRaw, err := s.reserveMint(ctx, role.GeneratorType)
	if err != nil {
		s.metrics.credentialsGenerated.With(role.GeneratorType, "error").Inc()
		return nil, err
	}
	// The mint runs under the reservation's grace: a cleanup claims the
	// reservation only after it, so the material write it may race is one
	// whose deadline has passed, and the cancelled record it keeps revokes
	// such a write when it lands.
	mintCtx, cancelMint := credentials.WithReservedCredentialID(ctx, reservedID), context.CancelFunc(func() {})
	if s.pendingMintGrace > 0 {
		mintCtx, cancelMint = context.WithTimeout(mintCtx, s.pendingMintGrace)
	}
	credential, err := generator.Generate(mintCtx, &grant)
	cancelMint()
	if err != nil {
		s.metrics.credentialsGenerated.With(role.GeneratorType, "error").Inc()
		s.abandonReservedMint(ctx, generator, reservedID, pendingKey, pendingRaw)
		return nil, api.NewOperationFailedError("generate credential", err)
	}
	if credential.CredentialID != reservedID {
		// The generator minted under its own ID: the record follows it.
		pendingKey, pendingRaw, err = s.moveReservedMint(ctx, role.GeneratorType, credential, pendingKey, pendingRaw)
		if err != nil {
			s.metrics.credentialsGenerated.With(role.GeneratorType, "error").Inc()
			s.cleanupMinted(ctx, generator, role.GeneratorType, credential)
			return nil, err
		}
	}

	// Create lease
	leasePath := fmt.Sprintf("credentials/%s/%s", req.RoleName, credential.CredentialID)
	leaseOpts := &lease.LeaseOptions{
		Renewable:   true,
		MaxRenewals: 10,
		// A renewal never takes the lease past the role's max TTL from
		// issuance.
		MaxTTL: role.MaxTTL,
		Metadata: map[string]string{
			leaseMetaRole:         req.RoleName,
			leaseMetaCredentialID: credential.CredentialID,
			leaseMetaGenerator:    role.GeneratorType,
		},
	}
	if tenantID, ok := tenantctx.Lookup(ctx); ok && tenantID != "" {
		leaseOpts.Metadata[leaseMetaTenantID] = tenantID
	}

	credLease, err := s.leaseManager.CreateLease(ctx, leasePath, ttl, leaseOpts)
	if err != nil {
		s.metrics.credentialsGenerated.With(role.GeneratorType, "error").Inc()
		s.cleanupMinted(ctx, generator, role.GeneratorType, credential)
		return nil, api.NewOperationFailedError("create lease", err)
	}

	// Associate lease with credential. The lease is what expiry tears down
	// on, so its deadline is the credential's.
	credential.LeaseID = credLease.LeaseID
	credential.ExpiresAt = credLease.ExpiresAt

	// Store credential
	// A generator that keeps its own material (credentials.MaterialKeeper)
	// gets a record with the IDs and times only: the secret Data goes to the
	// caller once, in this response, and is never written to the store.
	record := credential
	if keepsMaterial(generator) {
		stripped := *credential
		stripped.Data = credentials.DurableData(credential.Data)
		record = &stripped
	}
	if err := s.storeCredential(ctx, record); err != nil {
		s.metrics.credentialsGenerated.With(role.GeneratorType, "error").Inc()
		s.discardMinted(ctx, generator, credential, credLease.LeaseID)
		return nil, err
	}

	// The issuance completes only by winning its record from pending: a
	// mint cleanup that claimed it first is revoking the material, so the
	// issuance fails and its lease and credential record go too. A record
	// left by a failed delete is completed, and the retry only drops it.
	if err := s.completeIssuance(ctx, pendingKey, pendingRaw); err != nil {
		s.metrics.credentialsGenerated.With(role.GeneratorType, "error").Inc()
		if derr := s.store.Delete(ctx, CredentialPrefix+credential.CredentialID); derr != nil {
			s.logger.WithFields(map[string]interface{}{
				"credential_id": credential.CredentialID,
			}).WithError(derr).Warn("Credential record of a claimed issuance could not be deleted")
		}
		s.discardMinted(ctx, generator, credential, credLease.LeaseID)
		return nil, api.NewOperationFailedError("complete issuance", err)
	}

	s.metrics.credentialsGenerated.With(role.GeneratorType, "success").Inc()
	s.metrics.activeCredentials.Inc()

	s.logger.WithFields(map[string]interface{}{
		"credential_id": credential.CredentialID,
		"role":          req.RoleName,
		"lease_id":      credLease.LeaseID,
		"ttl":           ttl.String(),
	}).Info("Dynamic credential generated")

	// The material ID is teardown's handle on the minted value: it stays on
	// the durable record and is never part of the caller's response.
	public := *credential
	public.Data = credentials.PublicData(credential.Data)
	return &GenerateCredentialResponse{
		Credential: &public,
		Lease:      credLease,
		LeaseID:    credLease.LeaseID,
	}, nil
}

// RenewLease extends the expiration time of a credential lease.
func (s *dynamicSecretsHandler) RenewLease(ctx context.Context, req *RenewLeaseRequest) (*RenewLeaseResponse, error) {
	ctx, bindErr := bindCallerTenant(ctx)
	if bindErr != nil {
		return nil, bindErr
	}
	start := time.Now()
	defer func() {
		s.metrics.opDuration.With("renew_lease").Observe(time.Since(start).Seconds())
	}()

	if req == nil || req.LeaseID == "" {
		s.metrics.leasesRenewed.With("error").Inc()
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "dynamicSecretsHandler.RenewLease",
			Err:  stderrors.New("lease ID cannot be empty"),
		}
	}

	if ctx.Err() != nil {
		s.metrics.leasesRenewed.With("error").Inc()
		return nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "dynamicSecretsHandler.RenewLease",
			Err:  ctx.Err(),
		}
	}

	renewedLease, err := s.leaseManager.RenewLease(ctx, req.LeaseID, req.Increment)
	if err != nil {
		s.metrics.leasesRenewed.With("error").Inc()
		return nil, err
	}

	s.metrics.leasesRenewed.With("success").Inc()

	s.logger.WithFields(map[string]interface{}{
		"lease_id":    req.LeaseID,
		"renew_count": renewedLease.RenewCount,
	}).Info("Credential lease renewed")

	return &RenewLeaseResponse{
		Lease:     renewedLease,
		RenewedAt: time.Now(),
	}, nil
}

// RevokeLease revokes a credential lease immediately.
func (s *dynamicSecretsHandler) RevokeLease(ctx context.Context, req *RevokeLeaseRequest) (*RevokeLeaseResponse, error) {
	ctx, bindErr := bindCallerTenant(ctx)
	if bindErr != nil {
		return nil, bindErr
	}
	start := time.Now()
	defer func() {
		s.metrics.opDuration.With("revoke_lease").Observe(time.Since(start).Seconds())
	}()

	if req == nil || req.LeaseID == "" {
		s.metrics.leasesRevoked.With("error").Inc()
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "dynamicSecretsHandler.RevokeLease",
			Err:  stderrors.New("lease ID cannot be empty"),
		}
	}

	if ctx.Err() != nil {
		s.metrics.leasesRevoked.With("error").Inc()
		return nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "dynamicSecretsHandler.RevokeLease",
			Err:  ctx.Err(),
		}
	}

	// THE BACKING CREDENTIAL IS DESTROYED FIRST, and the order is the whole
	// point: revoking the lease before the generator has torn the credential
	// down would leave a live database login behind a record that says it is
	// gone, and nothing would ever revisit it — a revoked lease is terminal.
	// Destroying first means a generator failure leaves the lease ACTIVE, so the
	// caller sees the refusal and a retry converges.
	if err := s.destroyLeasedCredential(ctx, req.LeaseID); err != nil {
		s.metrics.leasesRevoked.With("error").Inc()
		return nil, err
	}

	// Revoke lease
	if err := s.leaseManager.RevokeLease(ctx, req.LeaseID); err != nil {
		s.metrics.leasesRevoked.With("error").Inc()
		return nil, err
	}

	s.metrics.leasesRevoked.With("success").Inc()
	s.metrics.activeCredentials.Dec()

	s.logger.WithField("lease_id", req.LeaseID).Info("Credential lease revoked")

	return &RevokeLeaseResponse{RevokedAt: time.Now()}, nil
}

// destroyLeasedCredential asks the generator that produced leaseID's credential
// to tear it down.
//
// WITHOUT THIS, REVOCATION WAS A BOOKKEEPING ENTRY. RevokeLease marked the lease
// and stopped; the database user, the cloud role or whatever else the generator
// had created stayed live and usable forever, and
// credentials.CredentialGenerator.Revoke — the SPI verb that exists precisely to
// undo a Generate — had no caller anywhere in the product. A lease whose
// revocation does not reach the thing it leases is not a control.
//
// It is driven off the LEASE's own metadata (credential_id, generator), which
// GenerateCredential wrote there. That keeps the lease the single handle a caller
// needs and avoids a second index from lease to credential.
//
// Every absence is tolerated, and each for its own reason: a lease with no
// credential metadata is not a generated credential (an account delivery grant
// is the common case, and it has no backing material to destroy); a credential
// record that is gone was already torn down; an unregistered generator cannot be
// asked, and refusing the revocation on that would make the lease permanently
// unrevocable on a deployment that has since dropped the plugin. What is NOT
// tolerated is the generator refusing: that is live material still standing.
func (s *dynamicSecretsHandler) destroyLeasedCredential(ctx context.Context, leaseID string) error {
	held, err := s.leaseManager.GetLease(ctx, leaseID)
	if err != nil {
		if lease.IsLeaseNotFound(err) {
			// Nothing to look up. RevokeLease below is idempotent and reports
			// its own answer.
			return nil
		}
		return err
	}

	// A revoked lease is terminal: its material was destroyed and its
	// record deleted when it was revoked. A retried revoke must not rebuild
	// the credential from the tombstone and delete by name again, which
	// would delete a replacement a caller has since stored under that name.
	if held.RevokedAt != nil {
		return nil
	}

	credentialID := held.Metadata[leaseMetaCredentialID]
	generatorType := held.Metadata[leaseMetaGenerator]
	if credentialID == "" || generatorType == "" {
		return nil
	}
	// A teardown that could destroy the material but not settle the record
	// is refused before it destroys anything.
	if err := s.requireGuardedStore("dynamicSecretsHandler.destroyLeasedCredential"); err != nil {
		return err
	}

	credential, credentialRaw, err := s.loadCredentialRaw(ctx, credentialID)
	if err != nil {
		return err
	}
	generator, genErr := s.generatorReg.Get(generatorType)
	recorded := credential != nil
	if !recorded {
		// No record: either the credential was already destroyed, or the
		// record was never written because GenerateCredential failed after
		// minting. A generator that keeps its own material is asked to
		// delete by ID — idempotently — so the lease that outlived the
		// failed bookkeeping is the cleanup obligation, and its expiry
		// discharges it.
		if genErr != nil || !keepsMaterial(generator) {
			return nil
		}
		// The cleanup belongs to the issuance that minted the material:
		// it is done only by claiming that issuance's still-pending record,
		// with the compare-and-swap completion uses, so the issuer can no
		// longer complete it and return a credential whose material this
		// teardown destroyed. With the record settled or gone, the mint
		// cleanup has already revoked the material, and a delete by name
		// would reach whatever is stored under the name now.
		claimed, err := s.claimPendingIssuance(ctx, credentialID)
		if err != nil {
			return err
		}
		if !claimed {
			return nil
		}
		credential = &credentials.Credential{CredentialID: credentialID, LeaseID: leaseID}
	}

	if genErr != nil {
		s.logger.WithFields(map[string]interface{}{
			"lease_id":      leaseID,
			"credential_id": credentialID,
			"generator":     generatorType,
		}).Warn("No generator registered to revoke this credential; revoking the lease only")
		return nil
	}

	// Only the teardown that claims the record it read revokes the material.
	// Two revokers, or a revoker and the expiry hook, can both have read the
	// record; once one has revoked and deleted it, a caller may store a
	// replacement under the released name, and the slower teardown's delete
	// by name would destroy that replacement. The claim is a compare-and-swap
	// against the exact bytes read, so the slower teardown finds the record
	// gone or claimed and leaves the material alone. The generator deletes the
	// backing credential only while it still holds the value this lease minted.
	//
	// A teardown that loses the claim reports a retryable conflict, never
	// success: the lease is revoked only once the material is confirmed
	// destroyed, and the claimer may yet fail or stop before it revokes. A
	// retry that finds the record gone knows the claimer finished, since the
	// record is deleted only after the material is.
	var hold *teardownHold
	if recorded {
		hold, err = s.claimCredentialTeardown(ctx, credentialID, credentialRaw)
		if err != nil {
			return err
		}
		if hold == nil {
			return teardownInProgressError(credentialID)
		}
	}

	if err := s.revokeUnderHold(ctx, generator, credential, hold); err != nil {
		if hold != nil {
			s.releaseCredentialTeardown(ctx, credentialID, hold)
		}
		return api.NewOperationFailedError("revoke generated credential", err)
	}
	if !recorded {
		return nil
	}
	if hold.claim.holdsSuperseded() {
		// A superseded claimer's revoke may still land, and deletes by
		// name: the record keeps the name reserved, and the lease is
		// retried until the record can go.
		if err := s.parkCredentialTeardown(ctx, credentialID, hold); err != nil {
			return err
		}
		return teardownInProgressError(credentialID)
	}

	// The record goes with the material, only as this teardown claimed it:
	// a teardown that took the lapsed claim over keeps it. A credential
	// record whose backing login no longer exists is a misleading
	// inventory, and the lease tombstone is what remains as evidence.
	deleted, err := s.deleteRecordIf(ctx, CredentialPrefix+credentialID, hold.claimed)
	if err != nil {
		return err
	}
	if !deleted {
		s.retireCredentialTeardown(ctx, credentialID, hold.claim.Token)
		return teardownInProgressError(credentialID)
	}

	s.logger.WithFields(map[string]interface{}{
		"lease_id":      leaseID,
		"credential_id": credentialID,
		"generator":     generatorType,
	}).Info("Generated credential destroyed")
	return nil
}

// claimCredentialTeardown claims the credential record of credentialID for
// one teardown: it rewrites raw, the exact record the teardown loaded, with
// a fresh claim that holds until the time it returns, by compare-and-swap.
// The claim is exclusive: a record that already carries a claim that has not
// lapsed is refused with a retryable conflict, so a teardown that read the
// record after another claimed it never takes the claim over. A claim lapses
// credentialTeardownClaimTTL plus credentialTeardownClaimSkew after it was
// taken; the claimer revokes under a deadline at the claim's end, so a
// teardown that takes over a lapsed claim never races the one that held it.
// It returns no hold when the record no longer holds raw: it is gone, or
// another teardown claimed it after this one read it.
func (s *dynamicSecretsHandler) claimCredentialTeardown(
	ctx context.Context, credentialID string, raw []byte) (*teardownHold, error) {
	key := CredentialPrefix + credentialID
	cas, ok := s.store.(issuanceSwapper)
	if !ok {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "dynamicSecretsHandler.claimCredentialTeardown",
			Err:  stderrors.New("dynamic secrets store offers no compare-and-swap"),
		}
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, api.NewStorageOperationError(
			"dynamicSecretsHandler.claimCredentialTeardown", "decode credential "+credentialID, err)
	}
	now := time.Now().UTC()
	claim := teardownClaim{}
	if held, present := fields[credentialTeardownClaimField]; present {
		prior := teardownClaim{}
		if err := json.Unmarshal(held, &prior); err != nil {
			return nil, api.NewStorageOperationError(
				"dynamicSecretsHandler.claimCredentialTeardown",
				"decode teardown claim of credential "+credentialID, err)
		}
		if (prior.Token != "" && now.Before(prior.Until.Add(credentialTeardownClaimSkew))) || prior.holdsSuperseded() {
			// A live claim, or a superseded claimer whose revoke may yet
			// land: the record stays as it is.
			return nil, teardownInProgressError(credentialID)
		}
		claim.Superseded = prior.Superseded
		if prior.Token != "" {
			claim.Superseded = append(slices.Clone(prior.Superseded), prior.Token)
			claim.SupersededAt = now
		}
	}
	token := make([]byte, 16)
	if _, err := rand.Read(token); err != nil {
		return nil, fmt.Errorf("claim teardown of credential %s: draw claim token: %w", credentialID, err)
	}
	claim.Token = hex.EncodeToString(token)
	claim.Until = now.Add(credentialTeardownClaimTTL)
	claimJSON, err := json.Marshal(claim)
	if err != nil {
		return nil, api.NewMarshalError(err)
	}
	fields[credentialTeardownClaimField] = claimJSON
	next, err := json.Marshal(fields)
	if err != nil {
		return nil, api.NewMarshalError(err)
	}
	swapped, err := cas.CompareAndSwap(ctx, key, raw, next)
	if err != nil {
		return nil, api.NewStorageOperationError(
			"dynamicSecretsHandler.claimCredentialTeardown", "claim credential "+credentialID, err)
	}
	if !swapped {
		return nil, nil
	}
	return &teardownHold{until: claim.Until, read: raw, claimed: next, claim: claim}, nil
}

// releaseCredentialTeardown gives back a claim whose teardown failed before
// the material was destroyed, so a retry can claim the record at once; it
// swaps the claimed bytes back to the record as read. A failure to release
// is logged: the claim then lapses on its own.
func (s *dynamicSecretsHandler) releaseCredentialTeardown(ctx context.Context, credentialID string, hold *teardownHold) {
	cas, ok := s.store.(issuanceSwapper)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mintCleanupTimeout)
	defer cancel()
	swapped, err := cas.CompareAndSwap(ctx, CredentialPrefix+credentialID, hold.claimed, hold.read)
	if err != nil {
		s.logger.WithFields(map[string]interface{}{
			"credential_id": credentialID,
			"error":         err.Error(),
		}).Warn("Could not release the teardown claim of a credential; it lapses on its own")
		return
	}
	if !swapped {
		// Another teardown took the lapsed claim over: this one's token
		// may be among its superseded claimers.
		s.retireCredentialTeardown(ctx, credentialID, hold.claim.Token)
	}
}

// retireCredentialTeardown reports that the revoke of the teardown holding
// token has returned: the token leaves the claim's superseded claimers, or,
// where the claim was handed back with it still the claimer, the claim
// ends. A swap lost to another writer (a superseded claimer retiring at the
// same time) re-reads the record and tries again until the report lands or
// mintCleanupTimeout passes, on a context the caller's cancellation does not
// end: a finished teardown left as the claimer would be taken over as a
// superseded claimer and hold the name for another quarantine. A read that
// fails leaves the record to wait out its quarantine.
func (s *dynamicSecretsHandler) retireCredentialTeardown(ctx context.Context, credentialID, token string) {
	cas, ok := s.store.(issuanceSwapper)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mintCleanupTimeout)
	defer cancel()
	key := CredentialPrefix + credentialID
	for ctx.Err() == nil {
		raw, err := s.store.Get(ctx, key)
		if err != nil {
			return
		}
		fields := map[string]json.RawMessage{}
		if err := json.Unmarshal(raw, &fields); err != nil {
			return
		}
		held, present := fields[credentialTeardownClaimField]
		if !present {
			return
		}
		claim := teardownClaim{}
		if err := json.Unmarshal(held, &claim); err != nil {
			return
		}
		switch {
		case slices.Contains(claim.Superseded, token):
			claim.Superseded = slices.DeleteFunc(slices.Clone(claim.Superseded), func(t string) bool { return t == token })
		case claim.Token == token:
			claim.Token = ""
			claim.Until = time.Time{}
		default:
			return
		}
		next, err := withTeardownClaim(fields, claim)
		if err != nil {
			return
		}
		if swapped, err := cas.CompareAndSwap(ctx, key, raw, next); err != nil || swapped {
			return
		}
	}
}

// parkCredentialTeardown ends the claim of a teardown that destroyed the
// material while a superseded claimer's revoke may still land: the record
// is kept, its claim given up but its superseded claimers held, so the name
// stays reserved and a retried teardown deletes the record once they have
// reported or their quarantine ended.
func (s *dynamicSecretsHandler) parkCredentialTeardown(ctx context.Context, credentialID string, hold *teardownHold) error {
	cas, ok := s.store.(issuanceSwapper)
	if !ok {
		return nil
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(hold.claimed, &fields); err != nil {
		return api.NewMarshalError(err)
	}
	parked := hold.claim
	parked.Token = ""
	parked.Until = time.Time{}
	next, err := withTeardownClaim(fields, parked)
	if err != nil {
		return err
	}
	parkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mintCleanupTimeout)
	defer cancel()
	swapped, err := cas.CompareAndSwap(parkCtx, CredentialPrefix+credentialID, hold.claimed, next)
	if err != nil {
		return api.NewStorageOperationError("dynamicSecretsHandler.parkCredentialTeardown", "park credential "+credentialID, err)
	}
	if !swapped {
		// The record moved since it was claimed: a superseded claimer
		// reported, or a successor took the lapsed claim over. Re-read it
		// and give up this teardown's claim, or retire its token from the
		// successor's superseded claimers, keeping what the others wrote.
		s.retireCredentialTeardown(ctx, credentialID, hold.claim.Token)
	}
	return nil
}

// withTeardownClaim encodes a credential record's fields with claim as its
// teardown claim.
func withTeardownClaim(fields map[string]json.RawMessage, claim teardownClaim) ([]byte, error) {
	claimJSON, err := json.Marshal(claim)
	if err != nil {
		return nil, api.NewMarshalError(err)
	}
	fields[credentialTeardownClaimField] = claimJSON
	data, err := json.Marshal(fields)
	if err != nil {
		return nil, api.NewMarshalError(err)
	}
	return data, nil
}

// credentialTeardownClaimField is the field a teardown's claim adds to a
// credential record; a credential decoder ignores it.
const credentialTeardownClaimField = "teardown_claim"

// credentialTeardownClaimTTL bounds how long one teardown holds a credential
// record's claim; the claimer's revocation runs under a deadline at its end.
const credentialTeardownClaimTTL = mintCleanupTimeout

// credentialTeardownClaimSkew is the margin past a claim's end before another
// teardown may take it over, for clock skew between nodes.
const credentialTeardownClaimSkew = 30 * time.Second

// teardownHold is a teardown's claim on a credential record: the time its
// claim ends, the record as read and the record as claimed.
type teardownHold struct {
	until   time.Time
	read    []byte
	claimed []byte
	claim   teardownClaim
}

// teardownClaim is the value of a credential record's teardown_claim field.
type teardownClaim struct {
	Token string    `json:"token"`
	Until time.Time `json:"until"`

	// Superseded and SupersededAt are mintCleanup's: the tokens of earlier
	// claimers whose claims lapsed and were taken over, whose revokes may
	// still be in flight, and the last takeover. The record, and so the
	// name, is not deleted while one is held.
	Superseded   []string  `json:"superseded,omitempty"`
	SupersededAt time.Time `json:"superseded_at,omitempty"`
}

// holdsSuperseded reports whether the record must stay for a superseded
// claimer whose revoke may still be in flight.
func (c *teardownClaim) holdsSuperseded() bool {
	return len(c.Superseded) > 0 && time.Since(c.SupersededAt) < mintCleanupSupersededQuarantine
}

// teardownInProgressError is the retryable refusal of a teardown that finds
// another teardown holding the credential record's claim: the lease stays
// active until the teardown that holds the claim has destroyed the material.
func teardownInProgressError(credentialID string) error {
	return &errors.QBError{
		Code: errors.ErrConflict,
		Op:   "dynamicSecretsHandler.destroyLeasedCredential",
		Err:  fmt.Errorf("teardown of credential %s is in progress on another worker; retry", credentialID),
	}
}

// revokeUnderHold has the generator revoke credential, under a deadline at
// the end of the teardown's claim when it holds one.
func (s *dynamicSecretsHandler) revokeUnderHold(ctx context.Context,
	generator credentials.CredentialGenerator, credential *credentials.Credential, hold *teardownHold) error {
	if hold != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, hold.until)
		defer cancel()
	}
	return generator.Revoke(ctx, credential)
}

// claimPendingIssuance claims the issuance record of credentialID for a
// teardown while it is still pending: it cancels the record by
// compare-and-swap against the exact bytes read, the swap completeIssuance
// races, and reports true only when this teardown won it. The cancelled
// record is kept for its retention, so a material write still in flight is
// revoked by the mint cleanup. A record that is gone, completed or settled is
// not claimed; one that changed between the read and the swap is a retryable
// conflict.
func (s *dynamicSecretsHandler) claimPendingIssuance(ctx context.Context, credentialID string) (bool, error) {
	key := MintCleanupPrefix + credentialID
	raw, err := s.store.Get(ctx, key)
	if err != nil {
		if errors.IsNotFound(err) {
			return false, nil
		}
		return false, api.NewStorageOperationError("dynamicSecretsHandler.claimPendingIssuance", "read issuance record", err)
	}
	if len(raw) == 0 {
		return false, nil
	}
	task := &mintCleanup{}
	if err := json.Unmarshal(raw, task); err != nil {
		return false, api.NewMarshalError(err)
	}
	if !task.Pending {
		return false, nil
	}
	next := *task
	next.Pending = false
	next.Cancelled = true
	next.CancelledAt = time.Now().UTC()
	swapped, err := s.swapIssuance(ctx, key, raw, &next)
	if err != nil {
		return false, err
	}
	if !swapped {
		// The issuer completed, or a cleanup claimed, the record since it
		// was read: the credential record or the cleanup now governs the
		// material. A retry decides on what it finds then.
		return false, teardownInProgressError(credentialID)
	}
	return true, nil
}

// destroyExpiredCredential is the lease manager's expiry hook: it tears
// down the credential an expired lease governed, in the tenant the lease
// was issued in, before the reaper marks the lease revoked.
func (s *dynamicSecretsHandler) destroyExpiredCredential(ctx context.Context, l *lease.Lease) error {
	if l == nil || l.Metadata[leaseMetaCredentialID] == "" || l.Metadata[leaseMetaGenerator] == "" {
		// Not a generated credential (an account delivery grant shares this
		// manager): nothing to tear down.
		return nil
	}
	// The reaper found and claimed the lease in the namespace bound to ctx,
	// and that namespace is the one the credential is torn down in: the
	// lease's own tenant field never rebinds it. A lease whose recorded
	// tenant is not the scanned one is refused and left for an operator,
	// as RetryMintCleanups leaves a cleanup record naming another tenant.
	// A pass with no tenant is the system namespace, which the generator is
	// told explicitly.
	scanned, bound := tenantctx.Lookup(ctx)
	if !bound {
		ctx = tenantctx.WithSystem(ctx)
	}
	// A lease issued before the tenant field was written has none: it was
	// found in, and belongs to, the scanned namespace. Only a field that is
	// present and names another tenant is refused.
	if recorded, has := l.Metadata[leaseMetaTenantID]; has && mintScopeTenant(recorded) != mintScopeTenant(scanned) {
		return &tenantctx.CrossTenantError{
			Operation:    "dynamic secrets expiry",
			CallerTenant: scanned,
			TargetTenant: l.Metadata[leaseMetaTenantID],
		}
	}
	return s.destroyLeasedCredential(ctx, l.LeaseID)
}

// discardMinted removes material GenerateCredential minted but could not
// finish bookkeeping for. When the material is gone the lease, if one was
// created, is revoked with it. When the material cannot be deleted the lease
// is KEPT: it names the credential, so its expiry teardown
// (destroyLeasedCredential) deletes the material later. With no lease there
// is no durable obligation left to hold, and the failure is logged as an
// error for the operator.
func (s *dynamicSecretsHandler) discardMinted(ctx context.Context, generator credentials.CredentialGenerator, credential *credentials.Credential, leaseID string) {
	fields := map[string]interface{}{
		"credential_id": credential.CredentialID,
		"lease_id":      leaseID,
	}
	if err := generator.Revoke(ctx, credential); err != nil {
		fields["error"] = err.Error()
		if leaseID != "" {
			s.logger.WithFields(fields).Warn("Minted credential could not be deleted; its lease is kept so expiry deletes it")
			return
		}
		s.logger.WithFields(fields).Error("Minted credential could not be deleted and has no lease")
		return
	}
	if leaseID == "" {
		return
	}
	if err := s.leaseManager.RevokeLease(ctx, leaseID); err != nil {
		fields["error"] = err.Error()
		s.logger.WithFields(fields).Warn("Lease of a discarded credential could not be revoked")
	}
}

// mintCleanupTimeout bounds one attempt to revoke minted material and settle
// its cleanup record.
const mintCleanupTimeout = 30 * time.Second

// mintCleanupRevokeBudget bounds the revoke of a pass that owns a cleanup
// record: the revoke runs under this deadline from the claim, and a pass
// whose revoke returns later does not settle the record. Its ownership lasts
// mintCleanupTimeout, so another pass takes it over only well after the
// owner stopped acting on it.
const mintCleanupRevokeBudget = mintCleanupTimeout / 2

// errMintCleanupOwnershipLapsed is returned by a cleanup pass whose revoke
// outlasted mintCleanupRevokeBudget: another pass may own the record now, so
// this one leaves it for the next pass to settle.
var errMintCleanupOwnershipLapsed = stderrors.New("dynamic secrets: the cleanup pass's ownership of the record lapsed during its revoke")

// mintCleanup is the durable record of minted material that has no lease to
// carry its teardown. Its Credential follows the credential record's rule:
// no Data for a generator that keeps its own material (it revokes by ID).
type mintCleanup struct {
	GeneratorType string                  `json:"generator_type"`
	TenantID      string                  `json:"tenant_id,omitempty"`
	Credential    *credentials.Credential `json:"credential"`

	// Pending marks the record written before the mint: the issuance may
	// still complete, so the retry revokes the material only when no
	// credential record shows that it did, and only after pendingMintGrace.
	Pending    bool      `json:"pending,omitempty"`
	ReservedAt time.Time `json:"reserved_at,omitempty"`

	// Completed marks an issuance that won the record from pending: its
	// lease and credential record govern the material, and the record is
	// only left over. A cleanup that wins it from pending writes Pending
	// false instead, and only then revokes the material, so an issuer and
	// the cleanup never both act on one mint.
	Completed bool `json:"completed,omitempty"`

	// Cancelled marks an issuance the cleanup won from pending before any
	// credential record was written. The record is kept for
	// cancelledMintRetention after CancelledAt: a material write still in
	// flight may land after the claim, and while the record is kept the
	// name reads as not found and each cleanup pass revokes it again.
	Cancelled   bool      `json:"cancelled,omitempty"`
	CancelledAt time.Time `json:"cancelled_at,omitempty"`

	// ReclaimingAt and ReclaimToken mark the pass that owns the record's
	// revoke: a cleanup pass revokes the material only after it has won
	// the record, as its scan read it, with a fresh token, so two nodes
	// scanning one record never both revoke from their snapshots. The
	// ownership lasts mintCleanupTimeout, the owner's own deadline; the
	// record, and so the name, stays reserved until the owner deletes it.
	ReclaimingAt time.Time `json:"reclaiming_at,omitempty"`
	ReclaimToken string    `json:"reclaim_token,omitempty"`

	// Settled marks a record whose owner finished its revoke: the owner
	// moves its own claim, token and all, to Settled before it deletes the
	// record, so a pass that took the record over meanwhile keeps it. Any
	// pass may delete a settled record.
	Settled bool `json:"settled,omitempty"`

	// Superseded holds the tokens of earlier owners whose ownership lapsed
	// and was taken over, and SupersededAt the last takeover. A lapsed
	// owner's revoke may still be in flight: cancelling its context does
	// not recall a delete already sent, and a credential store deletes by
	// name, so a late delete would destroy a replacement stored under a
	// released name. The record, and so the name, is therefore kept while
	// any token is here: each owner removes its own once its revoke has
	// returned, and only an owner that never reports (a node that died) is
	// outwaited, for mintCleanupSupersededQuarantine after SupersededAt.
	// Past it the record goes, but the name does not: its MintedNamePrefix
	// marker keeps it the service's, so no replacement is ever stored
	// under it for an outwaited delete to reach.
	Superseded   []string  `json:"superseded,omitempty"`
	SupersededAt time.Time `json:"superseded_at,omitempty"`
}

// mintCleanupSupersededQuarantine is how long a cleanup record is kept for a
// superseded owner that never reports its revoke returned.
const mintCleanupSupersededQuarantine = defaultCancelledMintRetention

// holdsSuperseded reports whether the record must stay for a superseded
// owner whose revoke may still be in flight.
func (t *mintCleanup) holdsSuperseded() bool {
	return len(t.Superseded) > 0 && time.Since(t.SupersededAt) < mintCleanupSupersededQuarantine
}

// claimMintCleanupRevoke wins the cleanup record at key, as raw holds it,
// for this pass's revoke. It reports false when another pass owns the revoke
// now, or the record no longer holds raw (another pass settled or claimed
// it after this scan read it).
func (s *dynamicSecretsHandler) claimMintCleanupRevoke(ctx context.Context, key string, raw []byte, task *mintCleanup) ([]byte, bool, error) {
	if !task.ReclaimingAt.IsZero() && time.Since(task.ReclaimingAt) < mintCleanupTimeout {
		return nil, false, nil
	}
	cas, ok := s.store.(issuanceSwapper)
	if !ok {
		return nil, false, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "dynamicSecretsHandler.claimMintCleanupRevoke",
			Err:  stderrors.New("dynamic secrets store offers no compare-and-swap"),
		}
	}
	token := make([]byte, 16)
	if _, err := rand.Read(token); err != nil {
		return nil, false, api.NewOperationFailedError("claim mint cleanup", err)
	}
	next := *task
	next.ReclaimingAt = time.Now().UTC()
	next.ReclaimToken = hex.EncodeToString(token)
	if task.ReclaimToken != "" {
		// A lapsed owner is taken over: its revoke may still be in flight,
		// so the name stays reserved until it reports.
		next.Superseded = append(slices.Clone(task.Superseded), task.ReclaimToken)
		next.SupersededAt = next.ReclaimingAt
	}
	owned, err := json.Marshal(&next)
	if err != nil {
		return nil, false, api.NewMarshalError(err)
	}
	swapped, err := cas.CompareAndSwap(ctx, key, raw, owned)
	if err != nil {
		return nil, false, api.NewStorageOperationError("dynamicSecretsHandler.claimMintCleanupRevoke", "claim cleanup record", err)
	}
	return owned, swapped, nil
}

// releaseMintCleanupRevoke hands back a record this pass owns and keeps:
// the record returns to the bytes the scan read, so the next pass may claim
// it at once. A failed release only delays that pass until the ownership
// lapses.
func (s *dynamicSecretsHandler) releaseMintCleanupRevoke(ctx context.Context, key string, owned, raw []byte, token string) {
	if cas, ok := s.store.(issuanceSwapper); ok {
		if swapped, err := cas.CompareAndSwap(ctx, key, owned, raw); err == nil && swapped {
			return
		}
	}
	// The record moved: another pass took it over, so this pass's token
	// may be among its superseded owners.
	s.retireMintCleanupRevoke(ctx, key, token)
}

// mintCleanupSwapAttempts bounds the re-reads of a record that moved under
// a pass retiring or settling its own ownership.
const mintCleanupSwapAttempts = 4

// retireMintCleanupRevoke reports that the revoke of the pass holding token
// has returned: the token leaves the record's superseded owners, or, where
// the record was handed back with it still the owner, the ownership ends.
// A failure is logged; the record then waits out its quarantine.
func (s *dynamicSecretsHandler) retireMintCleanupRevoke(ctx context.Context, key, token string) {
	cas, ok := s.store.(issuanceSwapper)
	if !ok {
		return
	}
	for range mintCleanupSwapAttempts {
		raw, err := s.store.Get(ctx, key)
		if err != nil {
			if !errors.IsNotFound(err) {
				s.logger.WithError(err).Warn("A cleanup pass could not report its revoke returned; the record waits out its quarantine")
			}
			return
		}
		task := &mintCleanup{}
		if err := json.Unmarshal(raw, task); err != nil {
			return
		}
		next := *task
		switch {
		case slices.Contains(task.Superseded, token):
			next.Superseded = slices.DeleteFunc(slices.Clone(task.Superseded), func(t string) bool { return t == token })
		case task.ReclaimToken == token:
			next.ReclaimToken = ""
			next.ReclaimingAt = time.Time{}
		default:
			return
		}
		data, err := json.Marshal(&next)
		if err != nil {
			return
		}
		if swapped, err := cas.CompareAndSwap(ctx, key, raw, data); err != nil || swapped {
			return
		}
	}
}

// settleMintCleanupRevoke moves the record this pass owns, under token, to
// Settled once its revoke succeeded. A record that moved only by a
// superseded owner's report is re-read and settled; one another pass took
// over is left to it. It returns the settled record as stored.
func (s *dynamicSecretsHandler) settleMintCleanupRevoke(ctx context.Context, key string, owned []byte, token string) ([]byte, *mintCleanup, error) {
	cas, ok := s.store.(issuanceSwapper)
	if !ok {
		return nil, nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "dynamicSecretsHandler.settleMintCleanupRevoke",
			Err:  stderrors.New("dynamic secrets store offers no compare-and-swap"),
		}
	}
	current := owned
	for range mintCleanupSwapAttempts {
		task := &mintCleanup{}
		if err := json.Unmarshal(current, task); err != nil {
			return nil, nil, api.NewMarshalError(err)
		}
		if task.ReclaimToken != token {
			return nil, nil, nil
		}
		task.Settled = true
		data, err := json.Marshal(task)
		if err != nil {
			return nil, nil, api.NewMarshalError(err)
		}
		swapped, err := cas.CompareAndSwap(ctx, key, current, data)
		if err != nil {
			return nil, nil, api.NewStorageOperationError("dynamicSecretsHandler.settleMintCleanupRevoke", "settle cleanup record", err)
		}
		if swapped {
			return data, task, nil
		}
		current, err = s.store.Get(ctx, key)
		if err != nil {
			if errors.IsNotFound(err) {
				return nil, nil, nil
			}
			return nil, nil, api.NewStorageOperationError("dynamicSecretsHandler.settleMintCleanupRevoke", "re-read cleanup record", err)
		}
	}
	return nil, nil, nil
}

// recordDeleter is the store's guarded delete: a record is removed only
// while it still holds the exact bytes the caller judged.
type recordDeleter interface {
	CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
}

// deleteRecordIf deletes the cleanup record at key only while it still
// holds expected, so a newer record written under the key (a delayed
// issuance's cleanup obligation) is never erased by a pass that judged an
// older one.
// requireGuardedStore refuses, before anything is minted or destroyed, a
// store that lacks a guarded operation issuance or teardown needs: the
// compare-and-swap that claims and settles a record, and the
// compare-and-delete that removes it. Over such a store a credential could
// be issued whose teardown destroys the material and then cannot finish.
func (s *dynamicSecretsHandler) requireGuardedStore(op string) error {
	if _, ok := s.store.(issuanceSwapper); !ok {
		return &errors.QBError{
			Code: errors.ErrInternal,
			Op:   op,
			Err:  stderrors.New("dynamic secrets store offers no compare-and-swap"),
		}
	}
	if _, ok := s.store.(recordDeleter); !ok {
		return &errors.QBError{
			Code: errors.ErrInternal,
			Op:   op,
			Err:  stderrors.New("dynamic secrets store offers no compare-and-delete"),
		}
	}
	return nil
}

func (s *dynamicSecretsHandler) deleteRecordIf(ctx context.Context, key string, expected []byte) (bool, error) {
	cad, ok := s.store.(recordDeleter)
	if !ok {
		return false, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "dynamicSecretsHandler.deleteRecordIf",
			Err:  stderrors.New("dynamic secrets store offers no compare-and-delete"),
		}
	}
	deleted, err := cad.CompareAndDelete(ctx, key, expected)
	if err != nil {
		return false, api.NewStorageOperationError("dynamicSecretsHandler.deleteRecordIf", "delete cleanup record", err)
	}
	return deleted, nil
}

// errIssuanceClaimed is returned by GenerateCredential when the mint-cleanup
// retry claimed the issuance record before the issuer completed it: the
// cleanup revokes the material, so the issuance fails.
var errIssuanceClaimed = stderrors.New("dynamic secrets: the issuance was claimed by mint cleanup before it completed")

// issuanceSwapper is the compare-and-swap the issuer and the mint cleanup
// compete through for an issuance record.
type issuanceSwapper interface {
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
}

// swapIssuance moves the issuance record at key from the bytes from to next.
// It reports false when the record no longer holds from.
func (s *dynamicSecretsHandler) swapIssuance(ctx context.Context, key string, from []byte, next *mintCleanup) (bool, error) {
	cas, ok := s.store.(issuanceSwapper)
	if !ok {
		return false, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "dynamicSecretsHandler.swapIssuance",
			Err:  stderrors.New("dynamic secrets store offers no compare-and-swap"),
		}
	}
	data, err := json.Marshal(next)
	if err != nil {
		return false, api.NewMarshalError(err)
	}
	swapped, err := cas.CompareAndSwap(ctx, key, from, data)
	if err != nil {
		return false, api.NewStorageOperationError("dynamicSecretsHandler.swapIssuance", "swap issuance record", err)
	}
	return swapped, nil
}

// completeIssuance moves the issuer's pending record to completed. It fails
// with errIssuanceClaimed when the cleanup claimed the record first; a record
// another node already marked completed (the cleanup found the credential
// record) is the issuer's win too.
func (s *dynamicSecretsHandler) completeIssuance(ctx context.Context, key string, pending []byte) error {
	task := &mintCleanup{}
	if err := json.Unmarshal(pending, task); err != nil {
		return api.NewMarshalError(err)
	}
	done := *task
	done.Pending = false
	done.Completed = true
	swapped, err := s.swapIssuance(ctx, key, pending, &done)
	if err != nil {
		return err
	}
	if !swapped {
		current, gerr := s.store.Get(ctx, key)
		now := &mintCleanup{}
		if gerr != nil || current == nil || json.Unmarshal(current, now) != nil || !now.Completed {
			return errIssuanceClaimed
		}
	}
	if err := s.store.Delete(ctx, key); err != nil {
		s.logger.WithFields(map[string]interface{}{"key": key}).WithError(err).
			Warn("Issuance record of a completed credential could not be deleted")
	}
	return nil
}

// defaultPendingMintGrace is the pendingMintGrace of a handler: far longer
// than an issuance takes.
const defaultPendingMintGrace = 5 * time.Minute

// defaultCancelledMintRetention is the cancelledMintRetention of a handler:
// several times the grace that bounds an issuer's mint, so a write the
// cleanup raced lands while the cancelled record still drives its revoke.
const defaultCancelledMintRetention = 4 * defaultPendingMintGrace

// mintScopeTenant is the tenant a mint-cleanup record is scoped to: the
// context's bound tenant, with the system tenant and no tenant alike "".
func mintScopeTenant(tenantID string) string {
	if tenantctx.IsSystem(tenantID) {
		return ""
	}
	return tenantID
}

// reserveMint reserves a credential ID and writes the issuance record naming
// it, before anything is minted. Nothing is minted when the write fails.
func (s *dynamicSecretsHandler) reserveMint(ctx context.Context, generatorType string) (string, string, []byte, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", "", nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "dynamicSecretsHandler.reserveMint",
			Err:  fmt.Errorf("credential id: %w", err),
		}
	}
	id := hex.EncodeToString(raw)
	key, raw, err := s.writeIssuanceRecord(ctx, generatorType, &credentials.Credential{CredentialID: id, Type: generatorType})
	if err != nil {
		return "", "", nil, err
	}
	return id, key, raw, nil
}

// writeIssuanceRecord writes the pending issuance record of credential, with
// its secret data left out, and returns its key.
func (s *dynamicSecretsHandler) writeIssuanceRecord(ctx context.Context, generatorType string, credential *credentials.Credential) (string, []byte, error) {
	record := *credential
	record.Data = nil
	task := &mintCleanup{
		GeneratorType: generatorType,
		Credential:    &record,
		Pending:       true,
		ReservedAt:    time.Now(),
	}
	if tenantID, ok := tenantctx.Lookup(ctx); ok {
		task.TenantID = tenantID
	}
	data, err := json.Marshal(task)
	if err != nil {
		return "", nil, api.NewMarshalError(err)
	}
	// The name is reserved for good before anything can be minted under it.
	if err := s.store.Put(ctx, MintedNamePrefix+credential.CredentialID, []byte(generatorType)); err != nil {
		return "", nil, api.NewStorageOperationError("dynamicSecretsHandler.reserveMint", "reserve credential name", err)
	}
	key := MintCleanupPrefix + credential.CredentialID
	if err := s.store.Put(ctx, key, data); err != nil {
		return "", nil, api.NewStorageOperationError("dynamicSecretsHandler.reserveMint", "write issuance record", err)
	}
	return key, data, nil
}

// moveReservedMint moves the issuance record to the ID a generator minted
// under when it did not use the reserved one.
func (s *dynamicSecretsHandler) moveReservedMint(ctx context.Context, generatorType string, credential *credentials.Credential, reservedKey string, reserved []byte) (string, []byte, error) {
	key, raw, err := s.writeIssuanceRecord(ctx, generatorType, credential)
	if err != nil {
		return reservedKey, reserved, err
	}
	if err := s.store.Delete(ctx, reservedKey); err != nil {
		s.logger.WithError(err).Warn("Unused issuance record could not be deleted")
	}
	return key, raw, nil
}

// abandonReservedMint cancels the issuance record of a failed Generate and
// revokes whatever it may have minted under the reserved ID. The cancelled
// record is kept for its retention, so a late write is revoked by the mint
// cleanup.
func (s *dynamicSecretsHandler) abandonReservedMint(
	ctx context.Context, generator credentials.CredentialGenerator, id, key string, raw []byte) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mintCleanupTimeout)
	defer cancel()
	fields := map[string]interface{}{"credential_id": id}
	// The issuance record is cancelled, never deleted: a material write
	// whose outcome the failed mint could not see may still land, and the
	// cancelled record keeps the name refused and has each cleanup pass
	// revoke it until the record's retention ends. The issuer cancels only
	// the record it reserved; a cleanup that already claimed it owns the
	// revocation, and a record left pending is claimed by the next pass.
	task := &mintCleanup{}
	if err := json.Unmarshal(raw, task); err != nil {
		s.logger.WithFields(fields).WithError(err).
			Warn("Issuance record of a failed mint could not be decoded; it is left for the mint cleanup")
		return
	}
	next := *task
	next.Pending = false
	next.Cancelled = true
	next.CancelledAt = time.Now().UTC()
	swapped, err := s.swapIssuance(cctx, key, raw, &next)
	if err != nil {
		s.logger.WithFields(fields).WithError(err).
			Warn("Issuance record of a failed mint could not be cancelled; it is left for the mint cleanup")
		return
	}
	if !swapped {
		return
	}
	if err := generator.Revoke(cctx, &credentials.Credential{CredentialID: id}); err != nil {
		s.logger.WithFields(fields).WithError(err).
			Warn("A failed mint could not be revoked; its cancelled issuance record is kept for retry")
	}
}

// cleanupMinted removes material GenerateCredential minted when the lease
// could not be created. With no lease, nothing else would ever revisit the
// material, so a cleanup record is written to the caller's store FIRST and
// deleted only once the generator has revoked the material: a revoke that
// fails (or a crash) leaves the record for RetryMintCleanups, which runs at
// boot (system store) and, per tenant through RetryTenantMintCleanups, on the
// server's tenant reaper tick. The work runs
// on a bounded context.WithoutCancel context, so a caller that gave up does
// not abandon the cleanup.
func (s *dynamicSecretsHandler) cleanupMinted(ctx context.Context, generator credentials.CredentialGenerator, generatorType string, credential *credentials.Credential) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mintCleanupTimeout)
	defer cancel()

	fields := map[string]interface{}{
		"credential_id": credential.CredentialID,
		"generator":     generatorType,
	}
	record := credential
	if keepsMaterial(generator) {
		stripped := *credential
		stripped.Data = credentials.DurableData(credential.Data)
		record = &stripped
	}
	task := &mintCleanup{GeneratorType: generatorType, Credential: record}
	if tenantID, ok := tenantctx.Lookup(ctx); ok {
		task.TenantID = tenantID
	}
	key := MintCleanupPrefix + credential.CredentialID
	data, err := json.Marshal(task)
	if err == nil {
		err = s.store.Put(cctx, key, data)
	}
	recorded := err == nil
	if !recorded {
		s.logger.WithFields(fields).WithError(err).Error("Cleanup record of a minted credential could not be written")
	}

	if err := generator.Revoke(cctx, credential); err != nil {
		fields["error"] = err.Error()
		if recorded {
			s.logger.WithFields(fields).Warn("Minted credential could not be deleted; its cleanup record is kept for retry")
			return
		}
		s.logger.WithFields(fields).Error("Minted credential could not be deleted and has no lease or cleanup record")
		return
	}
	if !recorded {
		return
	}
	if _, err := s.deleteRecordIf(cctx, key, data); err != nil {
		// The material is gone; a retry of the leftover record revokes an
		// absent credential, which the generators treat as done. A record
		// that no longer holds what this cleanup wrote is another
		// obligation, and is kept.
		s.logger.WithFields(fields).WithError(err).Warn("Cleanup record of a revoked minted credential could not be deleted")
	}
}

// RetryMintCleanups revokes the minted material whose cleanup records are in
// ctx's store and deletes each record whose revoke succeeds. A record whose
// revoke fails is kept for the next retry; every record is attempted and the
// failures are joined. It reports how many records it settled.
func (s *dynamicSecretsHandler) RetryMintCleanups(ctx context.Context) (int, error) {
	// A record is settled only in the tenant whose namespace holds it: the
	// scan's tenant, never the one the record names. A record naming another
	// tenant, or a credential other than its key's, is left alone.
	if err := s.requireGuardedStore("dynamicSecretsHandler.RetryMintCleanups"); err != nil {
		return 0, err
	}
	scanned, _ := tenantctx.Lookup(ctx)
	scanTenant := mintScopeTenant(scanned)
	type scannedTask struct {
		key  string
		raw  []byte
		task *mintCleanup
	}
	var tasks []scannedTask
	err := s.store.Scan(ctx, MintCleanupPrefix, func(key string, value []byte) error {
		task := &mintCleanup{}
		if err := json.Unmarshal(value, task); err != nil || task.Credential == nil || task.Credential.CredentialID == "" {
			s.logger.WithError(err).Warn("Skipping an undecodable minted credential cleanup record")
			return nil
		}
		credentialID := strings.TrimPrefix(key, MintCleanupPrefix)
		if task.Credential.CredentialID != credentialID || mintScopeTenant(task.TenantID) != scanTenant {
			s.logger.WithFields(map[string]interface{}{
				"key":           MintCleanupPrefix + credentialID,
				"credential_id": task.Credential.CredentialID,
			}).Warn("Skipping a minted credential cleanup record that does not match its key or tenant")
			return nil
		}
		tasks = append(tasks, scannedTask{key: MintCleanupPrefix + credentialID, raw: append([]byte(nil), value...), task: task})
		return nil
	})
	if err != nil {
		return 0, api.NewStorageOperationError("dynamicSecretsHandler.RetryMintCleanups", "scan cleanup records", err)
	}

	settled := 0
	var errs []error
	for _, st := range tasks {
		// A cancelled pass (the worker stopping) takes no further record.
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		done, err := s.retryMintCleanup(ctx, st.key, st.raw, st.task)
		if err != nil {
			errs = append(errs, fmt.Errorf("credential %s: %w", st.task.Credential.CredentialID, err))
			continue
		}
		if done {
			settled++
		}
	}
	return settled, stderrors.Join(errs...)
}

// retryMintCleanup revokes one recorded credential, in the tenant it was
// minted in, and deletes its record once the revoke succeeded.
func (s *dynamicSecretsHandler) retryMintCleanup(ctx context.Context, key string, raw []byte, task *mintCleanup) (bool, error) {
	// The scan's context, tenant and all, is kept: the record is settled in
	// the namespace it was found in.
	cctx, cancel := context.WithTimeout(ctx, mintCleanupTimeout)
	defer cancel()

	// claimed is set when this pass cancels a pending issuance.
	claimed := false
	// released is set once this pass has deleted the record it owns.
	released := false
	if task.Settled {
		// The owner revoked the material; only the record is left, kept
		// while a superseded owner's revoke may still be in flight. It is
		// deleted only as the scan read it: a record written over it since
		// is a newer obligation.
		if task.holdsSuperseded() {
			return false, nil
		}
		return s.deleteRecordIf(cctx, key, raw)
	}
	if task.Completed {
		// The issuance won its record: only the record is left over. The
		// issuer deletes it itself; one it left is dropped once well past
		// the grace, so an issuer still reading it back finds it.
		if time.Since(task.ReservedAt) < 2*s.pendingMintGrace {
			return false, nil
		}
		return s.deleteRecordIf(cctx, key, raw)
	}
	if task.Pending {
		if time.Since(task.ReservedAt) < s.pendingMintGrace {
			// An issuance may still be in flight.
			return false, nil
		}
		record, err := s.loadCredential(cctx, task.Credential.CredentialID)
		if err != nil {
			return false, err
		}
		// The cleanup acts only on a record it wins from pending, the
		// same record the issuer must win to complete: an issuance that
		// recorded its credential is completed for it, and any other is
		// claimed, so the issuer fails rather than return material the
		// cleanup revokes.
		// A claim with no credential record cancels the issuance: the
		// record is kept, so a material write still in flight is revoked
		// by a later pass when it lands and the name never reads as one
		// stored by hand.
		next := *task
		next.Pending = false
		next.Completed = record != nil
		next.Cancelled = record == nil
		if next.Cancelled {
			next.CancelledAt = time.Now().UTC()
		}
		swapped, err := s.swapIssuance(cctx, key, raw, &next)
		if err != nil {
			return false, err
		}
		if !swapped {
			// The issuer settled the record first; the next scan sees
			// what it left.
			return false, nil
		}
		if record != nil {
			// The issuance recorded its credential and its lease governs
			// the material: the record is completed for it, and left for
			// the issuer, or a later pass, to drop.
			return true, nil
		}
		task = &next
		claimed = true
	}

	generator, err := s.generatorReg.Get(task.GeneratorType)
	if err != nil {
		return false, err
	}
	// owned is the record as this pass's revoke claim wrote it, and ownedAt
	// a time no later than the claim.
	var owned []byte
	var ownedAt time.Time
	var token string
	rctx := cctx
	if !claimed {
		// The revoke acts on this scan's snapshot: it runs only once the
		// pass owns the record as the scan read it. A pass that lost the
		// record to another node, or found it settled and the name
		// released, never revokes from its snapshot.
		ownedAt = time.Now()
		var won bool
		owned, won, err = s.claimMintCleanupRevoke(cctx, key, raw, task)
		if err != nil || !won {
			return false, err
		}
		ownedTask := &mintCleanup{}
		if err := json.Unmarshal(owned, ownedTask); err != nil {
			return false, api.NewMarshalError(err)
		}
		token = ownedTask.ReclaimToken
		defer func() {
			if !released {
				s.releaseMintCleanupRevoke(cctx, key, owned, raw, token)
			}
		}()
		// The revoke ends well inside the ownership, so a pass that takes
		// the record over never overlaps it.
		var cancelRevoke context.CancelFunc
		rctx, cancelRevoke = context.WithDeadline(cctx, ownedAt.Add(mintCleanupRevokeBudget))
		defer cancelRevoke()
	}
	// A scan with no tenant is the system namespace: the generator is told
	// so explicitly, as every trusted background caller is.
	if _, ok := tenantctx.Lookup(rctx); !ok {
		rctx = tenantctx.WithSystem(rctx)
	}
	if err := generator.Revoke(rctx, task.Credential); err != nil {
		return false, api.NewOperationFailedError("revoke minted credential", err)
	}
	if owned != nil && time.Since(ownedAt) >= mintCleanupRevokeBudget {
		// A revoke that outlasted its budget may overlap a pass that took
		// the record over: this pass settles nothing.
		return false, errMintCleanupOwnershipLapsed
	}
	if task.Cancelled && (claimed || time.Since(task.CancelledAt) < s.cancelledMintRetention) {
		// A cancelled issuance keeps its record past the pass that claims
		// it, and until its retention ends: a late material write is
		// revoked by the next pass, and reads of the name stay refused.
		return claimed, nil
	}
	// The record is settled only from this pass's own claim: a pass that
	// took it over keeps it, and this pass's token is retired on the way
	// out.
	settledRaw, settledTask, err := s.settleMintCleanupRevoke(cctx, key, owned, token)
	if err != nil {
		return false, err
	}
	if settledTask == nil {
		return false, nil
	}
	released = true
	if settledTask.holdsSuperseded() {
		// A superseded owner's revoke may still land: the settled record
		// keeps the name reserved until it reports, or its quarantine ends.
		return true, nil
	}
	if _, err := s.deleteRecordIf(cctx, key, settledRaw); err != nil {
		return false, err
	}
	s.logger.WithFields(map[string]interface{}{
		"credential_id": task.Credential.CredentialID,
		"generator":     task.GeneratorType,
	}).Info("Minted credential awaiting cleanup revoked")
	return true, nil
}

// ReapTenantLeases runs one expiry pass of lm inside each listed tenant.
//
// The lease manager reads through the tenant-routed store, which scans only
// the store of the tenant bound to the context. The manager's own expiration
// loop runs with no tenant and so only ever sees the system store: a lease
// written inside a tenant's barrier is found only by a pass run under that
// tenant, and the expire hook then runs under the same tenant. The empty
// tenant is skipped (the manager's own loop covers it). Every tenant is
// visited even when an earlier one fails; the failures are joined.
func ReapTenantLeases(ctx context.Context, lm lease.LeaseManager, tenants []string) (int, error) {
	revoked := 0
	var errs []error
	for _, tenantID := range tenants {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		if tenantID == "" {
			continue
		}
		n, _, err := lm.ReapExpired(tenantctx.WithTenant(ctx, tenantID))
		revoked += n
		if err != nil {
			errs = append(errs, fmt.Errorf("tenant %s: %w", tenantID, err))
		}
	}
	return revoked, stderrors.Join(errs...)
}

// MintCleanupRetrier retries the minted-credential cleanup records in ctx's
// store; the dynamic secrets handler implements it.
type MintCleanupRetrier interface {
	RetryMintCleanups(ctx context.Context) (int, error)
}

var _ MintCleanupRetrier = (*dynamicSecretsHandler)(nil)

// RetryTenantMintCleanups runs r.RetryMintCleanups once per tenant. A cleanup
// record lives in the store of the tenant whose caller minted the material,
// so a tenant-less pass sees only the system store: each tenant's records are
// retried under that tenant's own context, never another's. The empty tenant
// runs under ctx unchanged (the system store). Every tenant is visited even
// after a failure; failures are joined with the tenant named, and the settled
// counts are summed.
func RetryTenantMintCleanups(ctx context.Context, r MintCleanupRetrier, tenants []string) (int, error) {
	settled := 0
	var errs []error
	for _, tenantID := range tenants {
		// A cancelled pass (the worker stopping) starts no further tenant.
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		tctx := ctx
		if tenantID != "" {
			tctx = tenantctx.WithTenant(ctx, tenantID)
		}
		n, err := r.RetryMintCleanups(tctx)
		settled += n
		if err != nil {
			errs = append(errs, fmt.Errorf("tenant %q: %w", tenantID, err))
		}
	}
	return settled, stderrors.Join(errs...)
}

// loadCredential reads one generated credential record, reporting a nil
// credential for one that is not there.
func (s *dynamicSecretsHandler) loadCredential(
	ctx context.Context, credentialID string) (*credentials.Credential, error) {
	credential, _, err := s.loadCredentialRaw(ctx, credentialID)
	return credential, err
}

// loadCredentialRaw is loadCredential that also returns the record's stored
// bytes, which a teardown claims the record against.
func (s *dynamicSecretsHandler) loadCredentialRaw(
	ctx context.Context, credentialID string) (*credentials.Credential, []byte, error) {
	data, err := s.store.Get(ctx, CredentialPrefix+credentialID)
	if err != nil {
		if errors.IsNotFound(err) {
			return nil, nil, nil
		}
		return nil, nil, api.NewStorageOperationError(
			"dynamicSecretsHandler.loadCredential", "read credential", err)
	}
	if len(data) == 0 {
		return nil, nil, nil
	}

	credential := &credentials.Credential{}
	if err := json.Unmarshal(data, credential); err != nil {
		return nil, nil, api.NewStorageOperationError(
			"dynamicSecretsHandler.loadCredential", "decode credential", err)
	}
	return credential, data, nil
}

// ListLeases returns all active leases.
//
// The lease manager's listing is every stored record: a revoked lease stays
// stored as a tombstone for the retention window, and an expired lease stays
// stored as it was until the reaper's next pass. Neither is active, so both
// are filtered out here — callers (the dashboard's "Active Leases" panel, the
// CLI's "lease list") present this listing as the live grants.
func (s *dynamicSecretsHandler) ListLeases(ctx context.Context, req *ListLeasesRequest) (*ListLeasesResponse, error) {
	ctx, bindErr := bindCallerTenant(ctx)
	if bindErr != nil {
		return nil, bindErr
	}
	start := time.Now()
	defer func() {
		s.metrics.opDuration.With("list_leases").Observe(time.Since(start).Seconds())
	}()

	if req == nil {
		req = &ListLeasesRequest{}
	}

	if ctx.Err() != nil {
		return nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "dynamicSecretsHandler.ListLeases",
			Err:  ctx.Err(),
		}
	}

	stored, err := s.leaseManager.ListLeases(ctx, req.Prefix)
	if err != nil {
		return nil, err
	}

	leases := make([]*lease.Lease, 0, len(stored))
	for _, l := range stored {
		if l.IsValid() {
			leases = append(leases, l)
		}
	}

	return &ListLeasesResponse{
		Leases: leases,
		Count:  len(leases),
	}, nil
}

// storeRole persists a role to storage.
func (s *dynamicSecretsHandler) storeRole(ctx context.Context, role *credentials.Role) error {
	data, err := json.Marshal(role)
	if err != nil {
		return api.NewMarshalError(err)
	}

	// A role is created with the store's guarded create, so of two
	// concurrent creators of one name, on any nodes, exactly one wins and
	// the other is told the role already exists. A store that cannot
	// arbitrate the create is refused rather than written unconditionally.
	creator, ok := s.store.(roleCreator)
	if !ok {
		return &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "dynamicSecretsHandler.storeRole",
			Err:  stderrors.New("role store offers no guarded create (PutIfAbsent)"),
		}
	}
	stored, err := creator.PutIfAbsent(ctx, RolePrefix+role.Name, data)
	if err != nil {
		return api.NewStorageOperationError("dynamicSecretsHandler.storeRole", "store role", err)
	}
	if !stored {
		return api.NewAlreadyExistsError("dynamicSecretsHandler.CreateRole", "role", role.Name)
	}

	return nil
}

// roleCreator is the guarded create a role is written with.
type roleCreator interface {
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
}

// roleCacheKey keys the role cache by the caller's tenant and the role name,
// so two tenants' roles of one name never share an entry.
// bindCallerTenant binds the caller's authenticated tenant explicitly, once,
// at the service boundary. tenantctx.FromContext accepts the tenant of an
// authenticated identity when no central binding is set, but the role cache,
// the lease metadata and the tenant-routed store read only the central
// binding (tenantctx.Lookup). Binding the resolved tenant here makes every
// one of them, and the generator, see the same tenant. A context with no
// tenant at all is refused with the MissingTenantError at every public entry
// point, so it never reaches the system-scoped store; a trusted system caller
// binds system scope explicitly (tenantctx.WithSystem).
func bindCallerTenant(ctx context.Context) (context.Context, error) {
	if _, ok := tenantctx.Lookup(ctx); ok {
		return ctx, nil
	}
	tenantID, err := tenantctx.FromContext(ctx, "dynamic secrets")
	if err != nil {
		return ctx, err
	}
	if tenantID == "" {
		return ctx, &tenantctx.MissingTenantError{Operation: "dynamic secrets"}
	}
	return tenantctx.WithTenant(ctx, tenantID), nil
}

// DynamicCredentialLeaseValidator checks the lease of a generated credential.
// The credential:// resolver asks it on every read of a dynamic credential.
type DynamicCredentialLeaseValidator interface {
	// ValidateCredentialLease returns nil only while the lease of the
	// credential with credentialID, in ctx's tenant, is active.
	ValidateCredentialLease(ctx context.Context, credentialID string) error
}

var _ DynamicCredentialLeaseValidator = (*dynamicSecretsHandler)(nil)

// ErrNotGeneratedCredential is ValidateCredentialLease's answer for an ID
// this service never minted: a credential stored by hand under a name that
// only looks generated is read as any other credential.
var ErrNotGeneratedCredential = stderrors.New("not a generated credential")

// ValidateCredentialLease returns nil only while the credential's lease is
// active: a credential still being issued, with no lease, or with a lease
// that is revoked or past its ExpiresAt is refused, whether or not the reaper
// has run. An ID with no credential record, no issuance record and no
// minted-name marker was never minted here, and is answered with
// ErrNotGeneratedCredential; a destroyed credential's ID is not found.
func (s *dynamicSecretsHandler) ValidateCredentialLease(ctx context.Context, credentialID string) error {
	ctx, bindErr := bindCallerTenant(ctx)
	if bindErr != nil {
		return bindErr
	}
	if credentialID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "dynamicSecretsHandler.ValidateCredentialLease",
			Err:  stderrors.New("credential id cannot be empty"),
		}
	}
	record, err := s.loadCredential(ctx, credentialID)
	if err != nil {
		return err
	}
	if record == nil {
		// The issuance record is written before the material and the
		// credential record is deleted only after the material: material
		// this service minted always has one of the two. With neither, the
		// name belongs to a credential stored under it by hand.
		pending, err := s.store.Get(ctx, MintCleanupPrefix+credentialID)
		if err != nil && !errors.IsNotFound(err) {
			return api.NewStorageOperationError("dynamicSecretsHandler.ValidateCredentialLease", "read issuance record", err)
		}
		if err != nil || len(pending) == 0 {
			// Issuance publishes the credential record and only then
			// deletes the issuance record, so an issuance that completed
			// between the two reads is seen by reading the credential
			// record again: the name is a hand-stored credential only
			// when it is still absent.
			record, err = s.loadCredential(ctx, credentialID)
			if err != nil {
				return err
			}
			if record == nil {
				// A credential whose records are all gone was destroyed,
				// and its name stays the service's: only a name with no
				// minted marker either is one stored by hand.
				minted, err := s.store.Get(ctx, MintedNamePrefix+credentialID)
				if err != nil && !errors.IsNotFound(err) {
					return api.NewStorageOperationError("dynamicSecretsHandler.ValidateCredentialLease", "read minted name", err)
				}
				if err != nil || len(minted) == 0 {
					return ErrNotGeneratedCredential
				}
				return api.NewNotFoundByNameError("dynamicSecretsHandler.ValidateCredentialLease", "credential", credentialID)
			}
		}
	}
	if record == nil || record.LeaseID == "" {
		return api.NewNotFoundByNameError("dynamicSecretsHandler.ValidateCredentialLease", "credential", credentialID)
	}
	if _, err := s.leaseManager.Validate(ctx, record.LeaseID); err != nil {
		return err
	}
	return nil
}

func roleCacheKey(ctx context.Context, name string) string {
	tenantID, ok := tenantctx.Lookup(ctx)
	if !ok || tenantID == "" {
		return name
	}
	return "\x00" + tenantID + "\x00" + name
}

// decodeRole decodes a stored role.
func decodeRole(op string, data []byte) (*credentials.Role, error) {
	role := &credentials.Role{}
	if err := json.Unmarshal(data, role); err != nil {
		return nil, api.NewStorageOperationError(op, "decode role", err)
	}
	return role, nil
}

// lookupRole returns the caller's role: from the cache, or on a miss from the
// caller's tenant-scoped store, caching what it finds under the caller's
// tenant. A role no store holds is (nil, nil).
func (s *dynamicSecretsHandler) lookupRole(ctx context.Context, name string) (*credentials.Role, error) {
	key := roleCacheKey(ctx, name)

	// The store is authoritative. A cached role is never served on its own:
	// another node may have deleted or replaced it, and the cache here only
	// learns of a change through this read.
	data, err := s.store.Get(ctx, RolePrefix+name)
	if err != nil && !errors.IsNotFound(err) {
		return nil, api.NewStorageOperationError("dynamicSecretsHandler.lookupRole", "read role", err)
	}
	if err != nil || len(data) == 0 {
		s.mu.Lock()
		delete(s.credentialRoles, key)
		s.mu.Unlock()
		return nil, nil
	}
	role, err := decodeRole("dynamicSecretsHandler.lookupRole", data)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.credentialRoles[key] = role
	s.mu.Unlock()
	return role, nil
}

// keepsMaterial reports whether generator keeps the secret material it
// generates in its own store (credentials.MaterialKeeper).
func keepsMaterial(generator credentials.CredentialGenerator) bool {
	keeper, ok := generator.(credentials.MaterialKeeper)
	return ok && keeper.KeepsMaterial()
}

// storeCredential persists a credential to storage. GenerateCredential hands
// it a record without Data for a generator that keeps its own material.
func (s *dynamicSecretsHandler) storeCredential(ctx context.Context, credential *credentials.Credential) error {
	data, err := json.Marshal(credential)
	if err != nil {
		return api.NewMarshalError(err)
	}

	if err := s.store.Put(ctx, CredentialPrefix+credential.CredentialID, data); err != nil {
		return api.NewStorageOperationError("dynamicSecretsHandler.storeCredential", "store credential", err)
	}

	return nil
}
