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

package embedded

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestServices_WriterClassRefused drives the services verbs, class api,
// over the embedded transport: a deployed service reads back class api, and
// every write to a service the descriptor class manages is refused with the
// typed *WriterClassRefusedError naming the object and both classes, the
// service left as it was.
func TestServices_WriterClassRefused(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	resolve := rt.Resolver(t)
	tr, err := New(&servicesMock{mockQuicBaaS: &mockQuicBaaS{}, services: service.NewServicesService(resolve)})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, tr.Close()) })
	client := servicesclient.NewClient(tr)
	acme := tenantctx.WithTenant(context.Background(), "acme")

	rec, err := client.Deploy(acme, sdkSigned(t, rt, "acme", "web"))
	require.NoError(t, err)
	require.NotNil(t, rec.Writer, "a deployed service carries its writer-class record")
	assert.Equal(t, "api", rec.Writer.Class)
	assert.Nil(t, rec.Writer.Owner, "class api has no owner")

	// The descriptor class manages "legacy": stored through the plane the
	// service serves, under that class.
	plane, err := resolve(acme)
	require.NoError(t, err)
	descriptor := writerclass.WithWriter(acme, writerclass.Record{Class: writerclass.ClassDescriptor})
	_, err = plane.Deploy(descriptor, "acme", rt.Sign(t, "acme", "legacy"))
	require.NoError(t, err)
	before, err := plane.Get(acme, "acme", "legacy")
	require.NoError(t, err)

	for _, verb := range []struct {
		name string
		op   string
		call func() error
	}{
		{"stop", "update", func() error { _, err := client.Stop(acme, "legacy"); return err }},
		{"restart", "update", func() error { _, err := client.Restart(acme, "legacy"); return err }},
		// Undeploy's first class write moves the service to undeploying.
		{"undeploy", "update", func() error { return client.Undeploy(acme, "legacy") }},
	} {
		t.Run(verb.name, func(t *testing.T) {
			err := verb.call()
			require.Error(t, err)
			var refused *sdkerrors.WriterClassRefusedError
			require.True(t, stderrors.As(err, &refused), "the refusal is typed: %v", err)
			assert.True(t, sdkerrors.IsWriterClassRefused(err))
			assert.True(t, sdkerrors.IsConflict(err), "the refusal is a conflict")
			assert.Equal(t, verb.op, refused.WriteOp)
			assert.Equal(t, "legacy", refused.Name)
			assert.Equal(t, sdkerrors.WriterClassRecord{Class: "descriptor"}, refused.Held)
			assert.Equal(t, sdkerrors.WriterClassRecord{Class: "api"}, refused.Writer)

			after, err := plane.Get(acme, "acme", "legacy")
			require.NoError(t, err, "a refused write leaves the service")
			assert.Equal(t, before.State, after.State, "a refused write changes no state")
			assert.Equal(t, before.Writer, after.Writer, "a refused write changes no class")
		})
	}

	// Another error passes through untyped.
	_, err = client.Stop(acme, "missing")
	require.Error(t, err)
	assert.False(t, sdkerrors.IsWriterClassRefused(err))
	assert.Equal(t, serviceplane.StateRunning, before.State)
}
