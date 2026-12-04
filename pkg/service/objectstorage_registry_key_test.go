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
	const key = "registry_manifest:x"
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
	require.Error(t, refuseRegistryKeys("tenant-a", "op", "ok", "registry_tag:r"))
	require.Error(t, refuseRegistryKeys("", "op", "registry_blob:sha256:x"))
	require.NoError(t, refuseRegistryKeys(objectscope.RegistryScope, "op", "registry_blob:sha256:x"))
	require.NoError(t, refuseRegistryKeys("tenant-a", "op", "bucket:object"))
}

// The registry scope no longer reads unowned entries, which an ordinary
// writer could have planted at a registry key.
func TestTenantMayAccess_RegistryScopeRefusesUnownedEntries(t *testing.T) {
	require.False(t, tenantMayAccess(objectscope.RegistryScope, ""))
	require.True(t, tenantMayAccess(objectscope.RegistryScope, objectscope.RegistryScope))
	require.False(t, tenantMayAccess("", objectscope.RegistryScope))
	require.False(t, tenantMayAccess("tenant-a", objectscope.RegistryScope))
}
