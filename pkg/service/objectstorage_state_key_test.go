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

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestObjectStorage_StateKeysWrittenOnlyByStateBackend: the tenant's object
// API reads a state back but cannot overwrite, delete, copy over, archive,
// restore or re-policy one; the state backend's scope writes it, and an
// ordinary object named like the old namespace is a different object
// (#3728).
func TestObjectStorage_StateKeysWrittenOnlyByStateBackend(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	tenant := tenantctx.WithTenant(context.Background(), "tenant1")
	state := objectscope.WithStateScope(tenant)
	key := objectscope.StateKeyspace + "prod"

	_, err := svc.PutObject(tenant, &PutObjectRequest{Key: key, Value: []byte("forged"), TenantID: "tenant1"})
	require.True(t, IsForbidden(err), "tenant PUT of a state key: %v", err)

	_, err = svc.PutObject(state, &PutObjectRequest{Key: key, Value: []byte(`{"serial":1}`), TenantID: "tenant1"})
	require.NoError(t, err)
	_, err = svc.PutObject(tenant, &PutObjectRequest{Key: "tfstate:prod", Value: []byte("ordinary"), TenantID: "tenant1"})
	require.NoError(t, err)

	got, err := svc.GetObject(tenant, &GetObjectRequest{Key: key, TenantID: "tenant1"})
	require.NoError(t, err, "the tenant reads its state back")
	require.Equal(t, []byte(`{"serial":1}`), got.Value)

	refused := map[string]func() error{
		"DeleteObject": func() error {
			_, err := svc.DeleteObject(tenant, &DeleteObjectRequest{Key: key, TenantID: "tenant1"})
			return err
		},
		"CopyObject": func() error {
			_, err := svc.CopyObject(tenant, &CopyObjectRequest{SourceKey: "tfstate:prod", DestinationKey: key, TenantID: "tenant1"})
			return err
		},
		"BatchPutObjects": func() error {
			_, err := svc.BatchPutObjects(tenant, &BatchPutObjectsRequest{Objects: []*PutObjectRequest{{Key: key, Value: []byte("x")}}, TenantID: "tenant1"})
			return err
		},
		"BatchDeleteObjects": func() error {
			_, err := svc.BatchDeleteObjects(tenant, &BatchDeleteObjectsRequest{Keys: []string{key}, TenantID: "tenant1"})
			return err
		},
		"ArchiveObject": func() error {
			_, err := svc.ArchiveObject(tenant, &ArchiveObjectRequest{Key: key, TargetStore: "archive", TenantID: "tenant1"})
			return err
		},
		"RestoreObject": func() error {
			_, err := svc.RestoreObject(tenant, &RestoreObjectRequest{Key: key, TenantID: "tenant1"})
			return err
		},
		"SetObjectPolicy": func() error {
			_, err := svc.SetObjectPolicy(tenant, &SetObjectPolicyRequest{Key: key, TenantID: "tenant1"})
			return err
		},
	}
	for op, call := range refused {
		err := call()
		require.True(t, IsForbidden(err), "tenant %s on a state key: %v", op, err)
	}

	got, err = svc.GetObject(tenant, &GetObjectRequest{Key: key, TenantID: "tenant1"})
	require.NoError(t, err)
	require.Equal(t, []byte(`{"serial":1}`), got.Value, "a refused write changed the state")

	got, err = svc.GetObject(tenant, &GetObjectRequest{Key: "tfstate:prod", TenantID: "tenant1"})
	require.NoError(t, err)
	require.Equal(t, []byte("ordinary"), got.Value)

	_, err = svc.DeleteObject(state, &DeleteObjectRequest{Key: key, TenantID: "tenant1"})
	require.NoError(t, err, "the state backend deletes a state")
}
