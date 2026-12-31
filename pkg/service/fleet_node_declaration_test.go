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

package service

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func boundFleetNodeDeclarations(t *testing.T, kv interfaces.KVStore) FleetNodeDeclarationService {
	t.Helper()
	svc := NewFleetNodeDeclarationService()
	require.NoError(t, svc.(FleetNodeDeclarationBinder).BindFleetNodeDeclarations(kv))
	return svc
}

func requireFleetNodeCode(t *testing.T, err error, code errors.ErrorCode) {
	t.Helper()
	var qb *errors.QBError
	require.ErrorAs(t, err, &qb)
	require.Equal(t, code, qb.Code, "error: %v", err)
}

func TestFleetNodeDeclaration_Lifecycle(t *testing.T) {
	svc := boundFleetNodeDeclarations(t, orchestration.NewMemoryTaskKV())
	acme := tenantctx.WithTenant(context.Background(), "acme")

	empty, err := svc.ListFleetNodeDeclarations(acme, "")
	require.NoError(t, err)
	require.Empty(t, empty)

	b, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "node-b", DNSNames: []string{"b.example.com"}})
	require.NoError(t, err)
	require.NotEmpty(t, b.ID)
	require.Equal(t, "acme", b.TenantID)
	require.False(t, b.CreatedAt.IsZero())
	a, err := svc.DeclareFleetNode(acme, "acme", &DeclareFleetNodeRequest{Name: "node-a"})
	require.NoError(t, err)

	byID, err := svc.GetFleetNodeDeclaration(acme, "", b.ID)
	require.NoError(t, err)
	require.Equal(t, b, byID)
	byName, err := svc.GetFleetNodeDeclarationByName(acme, "", "node-b")
	require.NoError(t, err)
	require.Equal(t, b, byName)
	list, err := svc.ListFleetNodeDeclarations(acme, "")
	require.NoError(t, err)
	require.Equal(t, []FleetNodeDeclaration{*a, *b}, list)

	require.NoError(t, svc.DeleteFleetNodeDeclaration(acme, "", b.ID))
	_, err = svc.GetFleetNodeDeclaration(acme, "", b.ID)
	requireFleetNodeCode(t, err, errors.ErrNotFound)
	requireFleetNodeCode(t, svc.DeleteFleetNodeDeclaration(acme, "", b.ID), errors.ErrNotFound)

	again, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "node-b", DNSNames: []string{"b.example.com"}})
	require.NoError(t, err, "a delete releases the names")
	require.NotEqual(t, b.ID, again.ID, "an id is never reused")
	_, err = svc.GetFleetNodeDeclaration(acme, "", b.ID)
	requireFleetNodeCode(t, err, errors.ErrNotFound)
}

func TestFleetNodeDeclaration_NamesAreReserved(t *testing.T) {
	svc := boundFleetNodeDeclarations(t, orchestration.NewMemoryTaskKV())
	acme := tenantctx.WithTenant(context.Background(), "acme")
	_, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "one", DNSNames: []string{"shared.example.com", "alias"}})
	require.NoError(t, err)

	for _, req := range []*DeclareFleetNodeRequest{
		{Name: "one"},
		{Name: "alias"},
		{Name: "two", DNSNames: []string{"one"}},
		{Name: "two", DNSNames: []string{"free.example.com", "shared.example.com"}},
	} {
		_, err := svc.DeclareFleetNode(acme, "", req)
		require.ErrorIs(t, err, ErrFleetNodeNameReserved, "%+v", req)
		requireFleetNodeCode(t, err, errors.ErrAlreadyExists)
	}
	_, err = svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "two", DNSNames: []string{"free.example.com"}})
	require.NoError(t, err, "a refused declaration reserves nothing")
}

func TestFleetNodeDeclaration_ConcurrentCreatesReserveOnce(t *testing.T) {
	svc := boundFleetNodeDeclarations(t, orchestration.NewMemoryTaskKV())
	acme := tenantctx.WithTenant(context.Background(), "acme")
	const callers = 8
	results := make([]error, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			_, results[i] = svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: fmt.Sprintf("n%d", i), DNSNames: []string{"shared"}})
		})
	}
	wg.Wait()
	created := 0
	for _, err := range results {
		if err == nil {
			created++
			continue
		}
		require.ErrorIs(t, err, ErrFleetNodeNameReserved)
	}
	require.Equal(t, 1, created)
}

func TestFleetNodeDeclaration_TenantIsolation(t *testing.T) {
	svc := boundFleetNodeDeclarations(t, orchestration.NewMemoryTaskKV())
	acme := tenantctx.WithTenant(context.Background(), "acme")
	other := tenantctx.WithTenant(context.Background(), "other")
	mine, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "node"})
	require.NoError(t, err)

	_, err = svc.GetFleetNodeDeclaration(other, "", mine.ID)
	requireFleetNodeCode(t, err, errors.ErrNotFound)
	requireFleetNodeCode(t, svc.DeleteFleetNodeDeclaration(other, "", mine.ID), errors.ErrNotFound)
	list, err := svc.ListFleetNodeDeclarations(other, "")
	require.NoError(t, err)
	require.Empty(t, list)

	_, err = svc.GetFleetNodeDeclaration(other, "acme", mine.ID)
	require.Error(t, err)
	_, err = svc.GetFleetNodeDeclarationByName(other, "acme", "node")
	require.Error(t, err)
	_, err = svc.ListFleetNodeDeclarations(other, "acme")
	require.Error(t, err)
	_, err = svc.DeclareFleetNode(other, "acme", &DeclareFleetNodeRequest{Name: "intruder"})
	require.Error(t, err)
	require.Error(t, svc.DeleteFleetNodeDeclaration(other, "acme", mine.ID))

	list, err = svc.ListFleetNodeDeclarations(acme, "")
	require.NoError(t, err)
	require.Equal(t, []FleetNodeDeclaration{*mine}, list, "nothing another tenant did changed the register")
}

func TestFleetNodeDeclaration_RefusesInvalidNames(t *testing.T) {
	svc := boundFleetNodeDeclarations(t, orchestration.NewMemoryTaskKV())
	acme := tenantctx.WithTenant(context.Background(), "acme")
	for name, req := range map[string]*DeclareFleetNodeRequest{
		"nil":             nil,
		"empty":           {},
		"upper case":      {Name: "Node"},
		"dotted name":     {Name: "a.b"},
		"slash":           {Name: "a/b"},
		"empty dns name":  {Name: "a", DNSNames: []string{""}},
		"wildcard":        {Name: "a", DNSNames: []string{"*.example.com"}},
		"trailing dot":    {Name: "a", DNSNames: []string{"b."}},
		"too long":        {Name: "a", DNSNames: []string{strings.Repeat("a.", 127) + "a"}},
		"name repeated":   {Name: "a", DNSNames: []string{"a"}},
		"dns repeated":    {Name: "a", DNSNames: []string{"b", "b"}},
		"too many extras": {Name: "a", DNSNames: make([]string, MaxFleetNodeDNSNames+1)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := svc.DeclareFleetNode(acme, "", req)
			requireFleetNodeCode(t, err, errors.ErrInvalidInput)
		})
	}
}

// faultyRegisterKV loses every guarded write, or fails the named verb.
type faultyRegisterKV struct {
	fleetNodeRegisterKV
	getErr, putErr, swapErr error
	loseWrites              bool
}

func (f *faultyRegisterKV) Get(ctx context.Context, key string) ([]byte, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.fleetNodeRegisterKV.Get(ctx, key)
}

func (f *faultyRegisterKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if f.putErr != nil || f.loseWrites {
		return false, f.putErr
	}
	return f.fleetNodeRegisterKV.PutIfAbsent(ctx, key, value)
}

func (f *faultyRegisterKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if f.swapErr != nil || f.loseWrites {
		return false, f.swapErr
	}
	return f.fleetNodeRegisterKV.CompareAndSwap(ctx, key, expected, next)
}

func TestFleetNodeDeclaration_SwapFailuresKeepTheDeclaration(t *testing.T) {
	acme := tenantctx.WithTenant(context.Background(), "acme")
	boom := stderrors.New("boom")
	kv := &faultyRegisterKV{fleetNodeRegisterKV: orchestration.NewMemoryTaskKV().(fleetNodeRegisterKV)}
	svc := boundFleetNodeDeclarations(t, kv)
	node, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "node"})
	require.NoError(t, err)

	kv.swapErr = boom
	_, err = svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "two"})
	require.ErrorIs(t, err, boom)
	requireFleetNodeCode(t, err, errors.ErrInternal)
	err = svc.DeleteFleetNodeDeclaration(acme, "", node.ID)
	require.ErrorIs(t, err, boom)
	requireFleetNodeCode(t, err, errors.ErrInternal)

	kv.swapErr, kv.loseWrites = nil, true
	err = svc.DeleteFleetNodeDeclaration(acme, "", node.ID)
	require.ErrorIs(t, err, ErrFleetNodeRegisterBusy)
	requireFleetNodeCode(t, err, errors.ErrConflict)

	kv.loseWrites = false
	list, err := svc.ListFleetNodeDeclarations(acme, "")
	require.NoError(t, err)
	require.Equal(t, []FleetNodeDeclaration{*node}, list, "a failed write changed the register")
}

func TestFleetNodeDeclaration_RefusesACallerWithoutAUsableTenant(t *testing.T) {
	svc := boundFleetNodeDeclarations(t, orchestration.NewMemoryTaskKV())
	verbs := map[string]func(ctx context.Context, tenant string) error{
		"declare": func(ctx context.Context, tenant string) error {
			_, err := svc.DeclareFleetNode(ctx, tenant, &DeclareFleetNodeRequest{Name: "node"})
			return err
		},
		"get": func(ctx context.Context, tenant string) error {
			_, err := svc.GetFleetNodeDeclaration(ctx, tenant, "id")
			return err
		},
		"get by name": func(ctx context.Context, tenant string) error {
			_, err := svc.GetFleetNodeDeclarationByName(ctx, tenant, "node")
			return err
		},
		"list": func(ctx context.Context, tenant string) error {
			_, err := svc.ListFleetNodeDeclarations(ctx, tenant)
			return err
		},
		"delete": func(ctx context.Context, tenant string) error {
			return svc.DeleteFleetNodeDeclaration(ctx, tenant, "id")
		},
	}
	for name, call := range verbs {
		t.Run(name, func(t *testing.T) {
			for _, named := range []string{"", "acme"} {
				err := call(context.Background(), named)
				var missing *tenantctx.MissingTenantError
				require.ErrorAs(t, err, &missing, "a named tenant is not an identity")
				requireFleetNodeCode(t, err, errors.ErrForbidden)
			}
			requireFleetNodeCode(t, call(tenantctx.WithTenant(context.Background(), "a/b"), ""), errors.ErrInvalidInput)
		})
	}
}

func TestFleetNodeDeclaration_StoreFailures(t *testing.T) {
	acme := tenantctx.WithTenant(context.Background(), "acme")
	boom := stderrors.New("boom")
	req := &DeclareFleetNodeRequest{Name: "node"}

	kv := &faultyRegisterKV{fleetNodeRegisterKV: orchestration.NewMemoryTaskKV().(fleetNodeRegisterKV), getErr: boom}
	svc := boundFleetNodeDeclarations(t, kv)
	_, err := svc.DeclareFleetNode(acme, "", req)
	require.ErrorIs(t, err, boom)
	_, err = svc.GetFleetNodeDeclaration(acme, "", "id")
	require.ErrorIs(t, err, boom)
	_, err = svc.ListFleetNodeDeclarations(acme, "")
	require.ErrorIs(t, err, boom)

	kv.getErr, kv.putErr = nil, boom
	_, err = svc.DeclareFleetNode(acme, "", req)
	require.ErrorIs(t, err, boom)

	kv.putErr, kv.loseWrites = nil, true
	_, err = svc.DeclareFleetNode(acme, "", req)
	require.ErrorIs(t, err, ErrFleetNodeRegisterBusy)
	requireFleetNodeCode(t, err, errors.ErrConflict)

	_, err = kv.fleetNodeRegisterKV.PutIfAbsent(acme, fleetNodeRegisterKeyspace+"acme", []byte("{"))
	require.NoError(t, err)
	_, err = svc.DeclareFleetNode(acme, "", req)
	requireFleetNodeCode(t, err, errors.ErrInternal)
}

func TestFleetNodeDeclaration_RegisterIsBounded(t *testing.T) {
	register := &fleetNodeRegister{Declarations: make([]FleetNodeDeclaration, MaxFleetNodeDeclarations)}
	kv := orchestration.NewMemoryTaskKV()
	acme := tenantctx.WithTenant(context.Background(), "acme")
	require.NoError(t, updateFleetNodeRegister(acme, kv.(fleetNodeRegisterKV), "test", "acme", func(r *fleetNodeRegister) error {
		*r = *register
		return nil
	}))
	_, err := boundFleetNodeDeclarations(t, kv).DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "node"})
	require.ErrorIs(t, err, ErrFleetNodeRegisterFull)
}

func TestFleetNodeDeclaration_Unbound(t *testing.T) {
	svc := NewFleetNodeDeclarationService()
	_, err := svc.ListFleetNodeDeclarations(tenantctx.WithTenant(context.Background(), "acme"), "")
	require.ErrorIs(t, err, ErrFleetNodeDeclarationsUnbound)
	requireFleetNodeCode(t, err, errors.ErrUnavailable)
	require.ErrorIs(t, svc.(FleetNodeDeclarationBinder).BindFleetNodeDeclarations(nil), ErrFleetNodeDeclarationsUnguarded)
}
