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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/parameterstore"
	sdksecrets "github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	sdkembedded "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
)

// embeddedVerbs calls every verb on path with ctx and returns each error and
// everything a reply carried.
type embeddedVerbs func(ctx context.Context, path string) (errs map[string]error, returned []string)

func embeddedParameterVerbs(tr transport.Transport) embeddedVerbs {
	client := parameterstore.NewClient(tr)
	return func(ctx context.Context, path string) (map[string]error, []string) {
		errs := map[string]error{}
		var returned []string
		_, errs["set"] = client.SetParameter(ctx, &parameterstore.SetParameterRequest{
			Path: path, Value: []byte("intruder"), Type: "string", Overwrite: true,
		})
		got, err := client.GetParameter(ctx, &parameterstore.GetParameterRequest{Path: path, WithDecryption: true})
		errs["get"] = err
		if got != nil && got.Parameter != nil {
			returned = append(returned, string(got.Parameter.Value))
		}
		listed, err := client.ListParameters(ctx, &parameterstore.ListParametersRequest{Prefix: "/", Recursive: true})
		errs["list"] = err
		if listed != nil {
			for _, p := range listed.Parameters {
				returned = append(returned, p.Path)
			}
		}
		_, errs["delete"] = client.DeleteParameter(ctx, &parameterstore.DeleteParameterRequest{Path: path})
		return errs, returned
	}
}

func embeddedSecretVerbs(tr transport.Transport) embeddedVerbs {
	client := sdksecrets.NewClient(tr)
	return func(ctx context.Context, path string) (map[string]error, []string) {
		errs := map[string]error{}
		var returned []string
		_, errs["store"] = client.Store(ctx, &sdksecrets.StoreSecretRequest{Path: path, Raw: []byte("intruder")})
		got, err := client.Get(ctx, path)
		errs["get"] = err
		if got != nil {
			returned = append(returned, got.Path)
		}
		listed, err := client.List(ctx, "")
		errs["list"] = err
		if listed != nil {
			returned = append(returned, listed.Paths...)
		}
		errs["delete"] = client.Delete(ctx, path)
		return errs, returned
	}
}

// refusedWithoutCaller reports a refusal for want of a caller. The secrets
// service reports its store's refusal as a failed operation, so the cause is
// looked for as well as the code.
func refusedWithoutCaller(err error) bool {
	var required *SecretCallerRequiredError
	return sdkerrors.IsUnauthorized(err) || errors.As(err, &required)
}

// TestOwnStores_RefusedCallersEmbedded proves the SDK's embedded client is
// refused by the parameter and secret stores when its caller belongs to
// another tenant than the one the call names, when the caller has no tenant
// and when the call has no identity: nothing is returned and the owner's
// record is the only one kept.
//
// A secrets call with neither an identity nor a tenant is the platform's own
// work, as at start-up: it is not refused, and it reaches the platform's
// secrets and never a tenant's. A parameters call of that kind is refused.
//
// A caller without the verb's permission is not a case here. The embedded
// transport is no authorization boundary and has no permission gate: linking
// the SDK into a process is the grant (docs/authorization/api.md). The network
// transports refuse that caller in
// test/integration/multiprotocol (TestOwnStores_RefusedCallersOnEveryTransport).
func TestOwnStores_RefusedCallersEmbedded(t *testing.T) {
	const path = "/app/kept"
	for _, store := range []struct {
		name  string
		build func(t *testing.T, srv *Server) service.QuicBaaS
		own   func(ctx context.Context, svc service.QuicBaaS) error
		read  func(ctx context.Context, svc service.QuicBaaS) (string, error)
		verbs func(tr transport.Transport) embeddedVerbs
		keys  func(t *testing.T, srv *Server) []string
		// bareIsPlatform says a call with no identity and no tenant acts as
		// the platform instead of being refused.
		bareIsPlatform bool
	}{
		{
			name: "parameters",
			build: func(t *testing.T, srv *Server) service.QuicBaaS {
				return parameterServiceOver(t, srv, srv.ownTenantStore())
			},
			own: func(ctx context.Context, svc service.QuicBaaS) error {
				return setParameter(ctx, svc.ParameterStoreService(), path, "v1", false)
			},
			read: func(ctx context.Context, svc service.QuicBaaS) (string, error) {
				return parameterValue(ctx, svc.ParameterStoreService(), path)
			},
			verbs: embeddedParameterVerbs,
			keys:  nodeParameterKeys,
		},
		{
			name: "secrets",
			build: func(t *testing.T, srv *Server) service.QuicBaaS {
				return secretsServiceOver(t, srv, srv.newTenantSecretsKVStore())
			},
			own: func(ctx context.Context, svc service.QuicBaaS) error {
				return storeSecret(ctx, svc.Secrets(), path, "v1")
			},
			read: func(ctx context.Context, svc service.QuicBaaS) (string, error) {
				return secretValue(ctx, svc.Secrets(), path)
			},
			verbs: embeddedSecretVerbs,
			keys:  nodeSecretKeys,

			bareIsPlatform: true,
		},
	} {
		t.Run(store.name, func(t *testing.T) {
			srv := newEnforcingNode(t)
			svc := store.build(t, srv)
			require.NoError(t, store.own(callerIn(aliceTenant), svc))
			before := store.keys(t, srv)
			require.NotEmpty(t, before)
			tr, err := sdkembedded.New(svc)
			require.NoError(t, err)
			verbs := store.verbs(tr)

			acme := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "bob", TenantID: "acme"})
			type refusedCaller struct {
				name    string
				ctx     context.Context
				refused func(error) bool
			}
			callers := []refusedCaller{
				{"another tenant, bound", tenantctx.WithTenant(acme, aliceTenant), sdkerrors.IsForbidden},
				{"another tenant, named", transport.ContextWithTenant(acme, aliceTenant), sdkerrors.IsForbidden},
				{"no tenant", qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "bob"}), sdkerrors.IsForbidden},
				{"no identity, naming a tenant", transport.ContextWithTenant(context.Background(), aliceTenant), refusedWithoutCaller},
			}
			if !store.bareIsPlatform {
				callers = append(callers, refusedCaller{"no identity", context.Background(), refusedWithoutCaller})
			}
			for _, caller := range callers {
				t.Run(caller.name, func(t *testing.T) {
					errs, returned := verbs(caller.ctx, path)
					for verb, err := range errs {
						if assert.Error(t, err, verb) {
							assert.True(t, caller.refused(err), "%s: %v", verb, err)
						}
					}
					assert.Empty(t, returned, "a refused call returns nothing")
					assert.ElementsMatch(t, before, store.keys(t, srv), "a refused call adds and removes no record")
					got, err := store.read(callerIn(aliceTenant), svc)
					require.NoError(t, err)
					assert.Equal(t, "v1", got, "the owner's value is unchanged")
				})
			}
			if store.bareIsPlatform {
				t.Run("no identity and no tenant is the platform", func(t *testing.T) {
					errs, _ := verbs(context.Background(), path)
					for verb, err := range errs {
						assert.NoError(t, err, verb)
					}
					assert.Subset(t, store.keys(t, srv), before, "the owner's records are all kept")
					got, err := store.read(callerIn(aliceTenant), svc)
					require.NoError(t, err)
					assert.Equal(t, "v1", got, "the platform's write and delete leave the owner's value")
				})
			}
		})
	}
}
