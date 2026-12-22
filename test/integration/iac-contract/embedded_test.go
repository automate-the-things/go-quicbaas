//go:build integration

package iaccontract

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestIaCContractKindsCoverTheirTypes: every entry of Kinds accounts for
// every field of its SDK create request, update request and read type, so a
// field added to one of them fails here until the table declares it.
func TestIaCContractKindsCoverTheirTypes(t *testing.T) {
	for _, k := range Kinds {
		t.Run(k.Name, func(t *testing.T) {
			assert.Empty(t, k.Coverage())
		})
	}
}

// TestIaCContractReadBackEmbedded drives every entry of Kinds through
// sdk/go on the embedded transport of a production server: refusals of what
// cannot be stored, create, read, update, lookup by name, delete, not found.
func TestIaCContractReadBackEmbedded(t *testing.T) {
	client := newEmbeddedClient(t)
	const tenant = "iac-contract"
	for _, k := range Kinds {
		t.Run(k.Name, func(t *testing.T) {
			require.Empty(t, k.Coverage())
			runSDK(t, k.ForEmbedded(), client, tenant)
		})
	}
}

// runSDK drives k through c in tenant.
func runSDK(t *testing.T, k Kind, c quicbaas.Client, tenant string) {
	ctx := context.Background()
	name := cli.UniqueKey("iac-" + k.Name)

	// What the server cannot store is refused, and nothing is stored.
	for _, f := range k.Fields {
		for i, v := range f.Refuse {
			refused := name + "-refused"
			req, err := k.CreateRequest(refused, tenant)
			require.NoError(t, err)
			require.NoError(t, setField(reflect.ValueOf(req).Elem(), f.Name, v))
			_, err = k.SDK.Create(ctx, c, tenant, req)
			require.Error(t, err, "%s: create with %s value %d must be refused", k.Name, f.Name, i)
			_, err = k.SDK.GetByName(ctx, c, tenant, refused)
			require.Error(t, err, "%s: a refused create must store nothing", k.Name)
		}
	}

	req, err := k.CreateRequest(name, tenant)
	require.NoError(t, err)
	created, err := k.SDK.Create(ctx, c, tenant, req)
	require.NoError(t, err)
	k.CheckRead(t, created, name, tenant, false)
	id, err := k.ID(created)
	require.NoError(t, err)

	read, err := k.SDK.Get(ctx, c, tenant, id)
	require.NoError(t, err)
	k.CheckRead(t, read, name, tenant, false)

	// A replace-only field the update request carries is refused.
	for _, field := range k.ReplaceOnly {
		f := k.field(field)
		if _, ok := k.UpdateRequest.FieldByName(field); !ok || f.Update == nil {
			continue
		}
		upd := reflect.New(k.UpdateRequest)
		require.NoError(t, setField(upd.Elem(), field, resolve(f.Update, name, tenant)))
		_, err := k.SDK.Update(ctx, c, tenant, id, upd.Interface())
		require.Error(t, err, "%s: update of replace-only %s must be refused", k.Name, field)
	}

	upd, err := k.UpdateRequestValue(name, tenant)
	require.NoError(t, err)
	_, err = k.SDK.Update(ctx, c, tenant, id, upd)
	require.NoError(t, err)
	read, err = k.SDK.Get(ctx, c, tenant, id)
	require.NoError(t, err)
	k.CheckRead(t, read, name, tenant, true)

	byName, err := k.SDK.GetByName(ctx, c, tenant, k.FinalName(name))
	require.NoError(t, err)
	gotID, err := k.ID(byName)
	require.NoError(t, err)
	assert.Equal(t, id, gotID, "%s: lookup by name finds the object", k.Name)

	require.NoError(t, k.SDK.Delete(ctx, c, tenant, id))
	_, err = k.SDK.Get(ctx, c, tenant, id)
	require.Error(t, err, "%s: a deleted object is not found", k.Name)
}

// newEmbeddedClient starts a production server in process and returns an
// sdk/go client on its embedded transport.
func newEmbeddedClient(t *testing.T) quicbaas.Client {
	t.Helper()
	dataDir := t.TempDir()

	cfg := config.EmbeddedConfig()
	cfg.IAM.SPIFFETrustDomain = helpers.SPIFFETrustDomain
	cfg.Storage.DataDir = filepath.Join(dataDir, "data")
	cfg.Storage.WALDir = filepath.Join(dataDir, "wal")
	cfg.Raft.NodeID = 1
	cfg.Logging.Level = "error"
	cfg.Server.Embedded = true

	srv, err := server.NewServer(cfg)
	require.NoError(t, err)
	require.NoError(t, srv.Start())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		assert.NoError(t, srv.Shutdown(ctx))
	})

	client, err := quicbaas.NewClient("embedded://local", quicbaas.WithEmbedded(srv.Service()))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	return client
}
