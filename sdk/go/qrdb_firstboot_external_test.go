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

package quicbaas_test

import (
	"context"
	"testing"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// The stubs below are an embedding host's first-boot dependencies written
// against the QuicBaaS SDK alone: every type their signatures name comes from
// this SDK, with no import of go-qrdb.

type stubTenants struct{}

func (stubTenants) CreateTenant(_ context.Context, id, displayName string, _ quicbaas.QRDBFirstBootIsolationType, _ ...quicbaas.QRDBFirstBootCreateTenantOption) (*quicbaas.QRDBFirstBootTenantInfo, error) {
	return &quicbaas.QRDBFirstBootTenantInfo{}, nil
}

type stubRoles struct{}

func (stubRoles) CreateRole(_ context.Context, _ *quicbaas.QRDBFirstBootCreateRoleRequest) (*quicbaas.QRDBFirstBootRole, error) {
	return &quicbaas.QRDBFirstBootRole{}, nil
}

func (stubRoles) GetRoleByName(_ context.Context, _, _ string) (*quicbaas.QRDBFirstBootRole, error) {
	return &quicbaas.QRDBFirstBootRole{}, nil
}

type stubUsers struct{}

func (stubUsers) CreateUser(_ context.Context, _ *quicbaas.QRDBFirstBootCreateUserRequest) (*quicbaas.QRDBFirstBootUser, error) {
	return &quicbaas.QRDBFirstBootUser{}, nil
}

type stubBinder struct{}

func (stubBinder) BindAdminCert(_ context.Context, _ string, _ uint64, _ string) error {
	return nil
}

var (
	_ quicbaas.QRDBFirstBootTenantCreator    = stubTenants{}
	_ quicbaas.QRDBFirstBootRoleCreator      = stubRoles{}
	_ quicbaas.QRDBFirstBootRoleNameResolver = stubRoles{}
	_ quicbaas.QRDBFirstBootUserCreator      = stubUsers{}
	_ quicbaas.QRDBFirstBootCertBinder       = stubBinder{}
)

// TestQRDBFirstBootDependencies_ComposeFromTheSDKAlone: a host outside the
// SDK package composes a nonempty dependency set using only QuicBaaS SDK
// names.
func TestQRDBFirstBootDependencies_ComposeFromTheSDKAlone(t *testing.T) {
	deps := quicbaas.QRDBFirstBootDependencies{
		Tenants:      stubTenants{},
		Users:        stubUsers{},
		Roles:        stubRoles{},
		RoleResolver: stubRoles{},
		Binder:       stubBinder{},
	}
	if deps.Tenants == nil {
		t.Fatal("Tenants is nil")
	}
	if deps.Users == nil {
		t.Fatal("Users is nil")
	}
	if deps.Roles == nil {
		t.Fatal("Roles is nil")
	}
	if deps.RoleResolver == nil {
		t.Fatal("RoleResolver is nil")
	}
	if deps.Binder == nil {
		t.Fatal("Binder is nil")
	}
}
