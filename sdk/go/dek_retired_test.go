// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-or-later

package quicbaas

import (
	"reflect"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// TestDEKClientNamesQRDBDEKService checks the bare name DEKClient, and its
// second name QRDBDEKClient, are go-qrdb's DEK service and not a client of
// this SDK's own.
func TestDEKClientNamesQRDBDEKService(t *testing.T) {
	want := reflect.TypeOf((*qrdbtransport.DEKClient)(nil)).Elem()
	if got := reflect.TypeOf((*DEKClient)(nil)).Elem(); got != want {
		t.Errorf("DEKClient is %s.%s, want go-qrdb's %s.%s", got.PkgPath(), got.Name(), want.PkgPath(), want.Name())
	}
	if got := reflect.TypeOf((*QRDBDEKClient)(nil)).Elem(); got != want {
		t.Errorf("QRDBDEKClient is %s.%s, want go-qrdb's %s.%s", got.PkgPath(), got.Name(), want.PkgPath(), want.Name())
	}
}

// TestSecurityServiceHoldsNoPathAddressedDEKAccessor checks Security() offers
// go-qrdb's tenant keyring as its only DEK accessor (row #1653, R4).
func TestSecurityServiceHoldsNoPathAddressedDEKAccessor(t *testing.T) {
	security := reflect.TypeOf((*SecurityService)(nil)).Elem()
	if _, ok := security.MethodByName("DEK"); ok {
		t.Error("SecurityService still has the retired DEK() accessor")
	}
	tenantDEK, ok := security.MethodByName("TenantDEK")
	if !ok {
		t.Fatal("SecurityService has no TenantDEK() accessor")
	}
	if got, want := tenantDEK.Type.Out(0), reflect.TypeOf((*DEKClient)(nil)).Elem(); got != want {
		t.Errorf("TenantDEK() returns %v, want DEKClient (%v)", got, want)
	}
}
