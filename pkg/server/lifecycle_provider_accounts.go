// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// seedDefaultProviderAccounts creates each tenant's default provider
// accounts: now for every tenant it can read (the IAM tenant records and
// go-qrdb's native tenant directory), again for each tenant whose barrier is
// unsealed later, and for each tenant created after startup, whatever its
// isolation and whichever API created it (the IAM tenant manager or go-qrdb's
// native tenant service). A tenant whose creation has not finished is left
// out: its created notification seeds it. A failure is logged, never fatal: a missing default
// account is something the user can add by hand, and must neither stop the
// server nor fail or undo a tenant's creation.
//
// The unseal and created observers are registered before the tenant
// snapshot is taken, so a tenant created or unsealed while the boot pass runs
// is seeded by its notification even when the snapshot misses it. Seeding is
// idempotent, so a tenant reached both ways is seeded once.
func (s *Server) seedDefaultProviderAccounts(ctx context.Context, store orchestration.AccountStore, providers *orchestration.AccountProviderRegistry) {
	s.tenantUnsealHooks.Register(tenantUnsealFunc(func(ctx context.Context, tenantID string) {
		s.seedTenantProviderAccounts(ctx, store, providers, tenantID)
	}))
	s.tenantCreatedHooks.Register(tenantCreatedFunc(func(ctx context.Context, tenantID string) {
		s.seedTenantProviderAccounts(ctx, store, providers, tenantID)
	}))
	for _, tenantID := range s.providerAccountTenants(ctx) {
		s.seedTenantProviderAccounts(ctx, store, providers, tenantID)
	}
}

// providerAccountTenants lists the tenants the boot pass seeds: the system
// tenant, every finished IAM tenant and every native tenant that has no
// unfinished IAM record. When the IAM records cannot be listed, an unfinished
// tenant looks like any other native one, so only the system tenant is listed.
//
// The native directory is read first: a creation writes its IAM record before
// its engine tenant, so every unfinished tenant in the directory has its
// record, or has finished, by the time the records are read.
func (s *Server) providerAccountTenants(ctx context.Context) []string {
	tenants := []string{orchestration.SystemTenantID}
	native := s.nativeTenantIDs(ctx)
	unfinished := map[string]bool{}
	add := func(tenantID string) {
		if tenantID != "" && !unfinished[tenantID] && !slices.Contains(tenants, tenantID) {
			tenants = append(tenants, tenantID)
		}
	}
	if s.iamComponents != nil && s.iamComponents.GetTenantManager() != nil {
		records, err := s.iamComponents.GetTenantManager().ListTenants(ctx, iam.ListOptions{})
		if err != nil {
			s.logger.Warnf("default provider accounts: tenants could not be listed, seeding the system tenant only: %v", err)
			return tenants
		}
		for _, record := range records {
			if record == nil {
				continue
			}
			unfinished[record.ID] = record.Provisioning != nil
			add(record.ID)
		}
	}
	for _, tenantID := range native {
		add(tenantID)
	}
	return tenants
}

// nativeTenantIDs lists go-qrdb's native tenant directory, which holds the
// tenants created through its tenant service (the SDK's TenantMgmt()) as
// well as the ones the IAM tenant manager provisions. It returns nil when
// there is no node tenant service yet, and logs and returns nil when the
// listing fails.
func (s *Server) nativeTenantIDs(ctx context.Context) []string {
	if s.tenantUnsealRouter == nil {
		return nil
	}
	infos, err := s.tenantUnsealRouter.ListTenants(ctx)
	if errors.Is(err, errTenantServiceUnavailable) {
		return nil
	}
	if err != nil {
		s.logger.Warnf("default provider accounts: native tenants could not be listed: %v", err)
		return nil
	}
	ids := make([]string, 0, len(infos))
	for _, info := range infos {
		if info.ID != "" {
			ids = append(ids, info.ID)
		}
	}
	return ids
}

// seedTenantProviderAccounts seeds one tenant's default provider accounts and
// logs what it created, each awaiting the credential its user sets at first
// login. A tenant that is not ready for them is skipped (see
// providerAccountsReady).
func (s *Server) seedTenantProviderAccounts(ctx context.Context, store orchestration.AccountStore, providers *orchestration.AccountProviderRegistry, tenantID string) {
	if !s.providerAccountsReady(ctx, tenantID) {
		return
	}
	created, err := orchestration.SeedDefaultProviderAccounts(migrationContext(ctx, tenantID), store, providers, tenantID)
	if err != nil {
		s.logger.Warnf("default provider accounts: tenant %s: %v", tenantID, err)
	}
	for _, a := range created {
		s.logger.Infof("default provider accounts: tenant %s: created %s (%s), awaiting its credential", tenantID, a.ID, a.Provider)
	}
}

// providerAccountsReady reports whether tenantID may be given its default
// provider accounts. A tenant whose record carries a provisioning mark is
// unfinished or being deleted: its created notification, which follows the
// finished record, seeds it. A tenant without a record, or with an ID that IAM
// cannot hold, is a native one and is ready. A record that cannot be read may
// be unfinished, so its tenant is skipped.
func (s *Server) providerAccountsReady(ctx context.Context, tenantID string) bool {
	if tenantID == orchestration.SystemTenantID || s.iamComponents == nil {
		return true
	}
	tenants := s.iamComponents.GetTenantManager()
	if tenants == nil {
		return true
	}
	record, err := iam.TenantRecord(ctx, tenants, tenantID)
	var invalidID *iam.InvalidTenantIDError
	switch {
	case dberrors.IsNotFound(err), errors.As(err, &invalidID):
		return true
	case err != nil:
		s.logger.Warnf("default provider accounts: tenant %s skipped, its record could not be read: %v", tenantID, err)
		return false
	case record != nil && record.Provisioning != nil:
		s.logger.Debugf("default provider accounts: tenant %s skipped, its creation or deletion has not finished", tenantID)
		return false
	}
	return true
}
