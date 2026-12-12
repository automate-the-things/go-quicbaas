package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Ordinary tenants and the system scope can neither write nor read a
// registry key, so no one can claim a key before the registry creates it
// (Codex round 13 P1).
func TestObjectStorage_RegistryKeysRefusedOutsideRegistryScope(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	const key = objectscope.RegistryKeyspace + "registry_manifest:x"
	for name, ctx := range map[string]context.Context{
		"tenant": tenantctx.WithTenant(context.Background(), "tenant-a"),
		"system": tenantctx.WithTenant(context.Background(), tenantctx.SystemTenantID),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := svc.PutObject(ctx, &PutObjectRequest{Key: key, Value: []byte("{}")})
			require.Error(t, err, "PutObject of a registry key")
			_, err = svc.GetObject(ctx, &GetObjectRequest{Key: key})
			require.Error(t, err, "GetObject of a registry key")
			_, err = svc.HeadObject(ctx, &HeadObjectRequest{Key: key})
			require.Error(t, err, "HeadObject of a registry key")
			_, err = svc.DeleteObject(ctx, &DeleteObjectRequest{Key: key})
			require.Error(t, err, "DeleteObject of a registry key")
		})
	}
}

func TestRefuseRegistryKeys(t *testing.T) {
	const blob = objectscope.RegistryKeyspace + "registry_blob:sha256:x"
	require.Error(t, refuseRegistryKeys("tenant-a", "op", "ok", objectscope.RegistryKeyspace+"registry_tag:r"))
	require.Error(t, refuseRegistryKeys("", "op", blob))
	require.NoError(t, refuseRegistryKeys(objectscope.RegistryScope, "op", blob))
	require.NoError(t, refuseRegistryKeys("tenant-a", "op", "bucket:object"))
	require.NoError(t, refuseRegistryKeys("tenant-a", "op", "registry_blob:sha256:x"))
}

// A tenant object stored under one of the registry's earlier key names
// stays an ordinary object after the registry moved to its own keyspace:
// its owner reads and deletes it, and another tenant still cannot.
func TestObjectStorage_TenantObjectUnderOldRegistryNameStaysReachable(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	owner := tenantctx.WithTenant(context.Background(), "tenant-a")
	other := tenantctx.WithTenant(context.Background(), "tenant-b")
	for _, key := range []string{"registry_blob:x", "registry_blob_size:x", "registry_tag:r"} {
		t.Run(key, func(t *testing.T) {
			_, err := svc.PutObject(owner, &PutObjectRequest{Key: key, Value: []byte("tenant bytes")})
			require.NoError(t, err)
			_, err = svc.GetObject(other, &GetObjectRequest{Key: key})
			require.Error(t, err, "another tenant reads the object")
			got, err := svc.GetObject(owner, &GetObjectRequest{Key: key})
			require.NoError(t, err)
			require.Equal(t, []byte("tenant bytes"), got.Value)
			_, err = svc.HeadObject(owner, &HeadObjectRequest{Key: key})
			require.NoError(t, err)
			_, err = svc.DeleteObject(owner, &DeleteObjectRequest{Key: key})
			require.NoError(t, err)
			_, err = svc.GetObject(owner, &GetObjectRequest{Key: key})
			require.Error(t, err, "object still present after delete")
		})
	}
}

// The registry scope no longer reads unowned entries, which an ordinary
// writer could have planted at a registry key.
func TestTenantMayAccess_RegistryScopeRefusesUnownedEntries(t *testing.T) {
	require.False(t, tenantMayAccess(objectscope.RegistryScope, ""))
	require.True(t, tenantMayAccess(objectscope.RegistryScope, objectscope.RegistryScope))
	require.False(t, tenantMayAccess("", objectscope.RegistryScope))
	require.False(t, tenantMayAccess("tenant-a", objectscope.RegistryScope))
}
