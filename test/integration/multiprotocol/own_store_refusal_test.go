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

//go:build integration

package multiprotocol

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/quic-go/quic-go/http3"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/parameterstore"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// ownStoreCaller is one caller of the stores over one transport. The SDK client
// carries every verb it has a route for. It has none for parameters over REST
// and QUIC, which go to the server's HTTP routes, and no matching request form
// for secrets over MCP, which go to the server's tools.
type ownStoreCaller struct {
	quicbaas.Client
	transport cli.Transport
	http      *http.Client
	baseURL   string
	bearer    string
	tenant    string
}

// overHTTP says the parameter verbs go to the server's HTTP routes.
func (c *ownStoreCaller) overHTTP() bool {
	return c.transport == cli.TransportREST || c.transport == cli.TransportQUIC
}

// doHTTP sends one request to an HTTP route and decodes the reply into out. A
// refusal comes back as the SDK error its status stands for.
func (c *ownStoreCaller) doHTTP(ctx context.Context, method, path string, body, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	reply, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	op := method + " " + path
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		if out == nil {
			return nil
		}
		return json.Unmarshal(reply, out)
	case http.StatusUnauthorized:
		return sdkerrors.NewUnauthorized(op, string(reply))
	case http.StatusForbidden:
		return sdkerrors.NewForbidden(op, string(reply))
	case http.StatusNotFound:
		return sdkerrors.NewNotFound(op, string(reply))
	default:
		return fmt.Errorf("%s: HTTP %d: %s", op, resp.StatusCode, reply)
	}
}

// callTool calls one MCP tool, naming the caller's tenant when it has one, and
// decodes the result into out.
func (c *ownStoreCaller) callTool(ctx context.Context, tool string, args map[string]any, out any) error {
	if c.tenant != "" {
		args["tenant_id"] = c.tenant
	}
	result, err := c.Transport().Request(ctx, "MCP", tool, args)
	if err != nil || out == nil {
		return err
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// ownStore is one of go-quicbaas's own per-tenant stores.
type ownStore struct {
	name string
	// root starts every path of the store: a parameter's path is absolute, a
	// secret's is not.
	root string
	put  func(ctx context.Context, c *ownStoreCaller, path, value string) error
	// get returns the value the reply carries for path.
	get func(ctx context.Context, c *ownStoreCaller, path string) (string, error)
	del func(ctx context.Context, c *ownStoreCaller, path string) error
	// list returns every path the reply lists. Over gRPC, Unix and MCP the
	// secrets list takes no prefix, so the reply can hold paths outside it.
	list func(ctx context.Context, c *ownStoreCaller, prefix string) ([]string, error)
	// namesTenant says the store's verbs read the tenant a request names and
	// refuse one that is not the caller's. The other store's verbs read no
	// tenant from a request: they act in the caller's own tenant, where
	// another tenant's path does not exist.
	namesTenant bool
}

// secretPayload is the form the secrets client stores a secret's data in.
type secretPayload struct {
	Value string `json:"value"`
}

var ownStores = []ownStore{
	{
		name: "parameters",
		root: "/",
		put: func(ctx context.Context, c *ownStoreCaller, path, value string) error {
			if c.overHTTP() {
				return c.doHTTP(ctx, http.MethodPut, "/api/v1/parameters"+path,
					map[string]any{"value": []byte(value), "type": "string", "overwrite": true}, nil)
			}
			_, err := c.ParameterStore().SetParameter(ctx, &parameterstore.SetParameterRequest{
				Path: path, Value: []byte(value), Type: "string", Overwrite: true,
			})
			return err
		},
		get: func(ctx context.Context, c *ownStoreCaller, path string) (string, error) {
			if c.overHTTP() {
				var reply struct {
					Parameter struct {
						Value []byte `json:"value"`
					} `json:"parameter"`
				}
				err := c.doHTTP(ctx, http.MethodGet, "/api/v1/parameters"+path, nil, &reply)
				return string(reply.Parameter.Value), err
			}
			resp, err := c.ParameterStore().GetParameter(ctx, &parameterstore.GetParameterRequest{Path: path, WithDecryption: true})
			if resp == nil || resp.Parameter == nil {
				return "", err
			}
			return string(resp.Parameter.Value), err
		},
		del: func(ctx context.Context, c *ownStoreCaller, path string) error {
			if c.overHTTP() {
				return c.doHTTP(ctx, http.MethodDelete, "/api/v1/parameters"+path, nil, nil)
			}
			_, err := c.ParameterStore().DeleteParameter(ctx, &parameterstore.DeleteParameterRequest{Path: path})
			return err
		},
		list: func(ctx context.Context, c *ownStoreCaller, prefix string) ([]string, error) {
			var paths []string
			if c.overHTTP() {
				var reply struct {
					Parameters []struct {
						Path string `json:"path"`
					} `json:"parameters"`
				}
				err := c.doHTTP(ctx, http.MethodGet, "/api/v1/parameters?prefix="+url.QueryEscape(prefix), nil, &reply)
				for _, p := range reply.Parameters {
					paths = append(paths, p.Path)
				}
				return paths, err
			}
			resp, err := c.ParameterStore().ListParameters(ctx, &parameterstore.ListParametersRequest{Prefix: prefix, Recursive: true})
			if resp == nil {
				return nil, err
			}
			for _, p := range resp.Parameters {
				paths = append(paths, p.Path)
			}
			return paths, err
		},
	},
	{
		name: "secrets",
		put: func(ctx context.Context, c *ownStoreCaller, path, value string) error {
			if c.transport == cli.TransportMCP {
				data, err := json.Marshal(secretPayload{Value: value})
				if err != nil {
					return err
				}
				return c.callTool(ctx, "quicbaas_secrets_store", map[string]any{"name": path, "data": data}, nil)
			}
			_, err := c.Security().Secrets().Store(ctx, &secrets.StoreSecretRequest{
				Path: path, Data: map[string]interface{}{"value": value},
			})
			return err
		},
		get: func(ctx context.Context, c *ownStoreCaller, path string) (string, error) {
			if c.transport == cli.TransportMCP {
				var reply struct {
					Data []byte `json:"data"`
				}
				if err := c.callTool(ctx, "quicbaas_secrets_get", map[string]any{"secret_id": path}, &reply); err != nil {
					return string(reply.Data), err
				}
				var payload secretPayload
				err := json.Unmarshal(reply.Data, &payload)
				return payload.Value, err
			}
			secret, err := c.Security().Secrets().Get(ctx, path)
			if secret == nil {
				return "", err
			}
			return fmt.Sprint(secret.Data["value"]), err
		},
		del: func(ctx context.Context, c *ownStoreCaller, path string) error {
			if c.transport == cli.TransportMCP {
				return c.callTool(ctx, "quicbaas_secrets_delete", map[string]any{"secret_id": path}, nil)
			}
			return c.Security().Secrets().Delete(ctx, path)
		},
		list: func(ctx context.Context, c *ownStoreCaller, prefix string) ([]string, error) {
			if c.transport == cli.TransportMCP {
				var reply struct {
					Secrets []struct {
						SecretID string `json:"secret_id"`
					} `json:"secrets"`
				}
				err := c.callTool(ctx, "quicbaas_secrets_list", map[string]any{}, &reply)
				paths := make([]string, 0, len(reply.Secrets))
				for _, secret := range reply.Secrets {
					paths = append(paths, secret.SecretID)
				}
				return paths, err
			}
			resp, err := c.Security().Secrets().List(ctx, prefix)
			if resp == nil {
				return nil, err
			}
			return resp.Paths, err
		},
		namesTenant: true,
	},
}

// under returns the paths that start with prefix.
func under(prefix string, paths []string) []string {
	var kept []string
	for _, path := range paths {
		if strings.HasPrefix(path, prefix) {
			kept = append(kept, path)
		}
	}
	return kept
}

// ownStoreClient connects an SDK client over tr that presents only bearer, or
// nothing when bearer is empty, and names namedTenant when it is not empty.
// The TLS config carries no client certificate, so the server knows the caller
// by the bearer alone.
func ownStoreClient(t *testing.T, tr cli.Transport, bearer, namedTenant string) *ownStoreCaller {
	t.Helper()
	tlsCfg, err := helpers.IntegrationTLSConfig()
	require.NoError(t, err)

	opts := []quicbaas.Option{quicbaas.WithTimeout(30 * time.Second)}
	if bearer != "" {
		opts = append(opts, quicbaas.WithAuthToken(bearer))
	}
	if namedTenant != "" {
		opts = append(opts, quicbaas.WithTenant(namedTenant))
	}
	var addr string
	switch tr {
	case cli.TransportREST:
		addr = os.Getenv("QUICBAAS_REST_ADDRESS")
		opts = append(opts, quicbaas.WithREST())
	case cli.TransportGRPC:
		addr = os.Getenv("QUICBAAS_GRPC_ADDRESS")
	case cli.TransportQUIC:
		addr = os.Getenv("QUICBAAS_QUIC_ADDRESS")
		tlsCfg = helpers.QUICTLSConfig(tlsCfg)
		opts = append(opts, quicbaas.WithQUIC())
	case cli.TransportMCP:
		addr = os.Getenv("QUICBAAS_MCP_ADDRESS")
		opts = append(opts, quicbaas.WithMCP())
	case cli.TransportUnix:
		socket := os.Getenv("QUICBAAS_UNIX_SOCKET")
		addr = "unix://" + socket
		tlsCfg.ServerName = "localhost"
		opts = append(opts, quicbaas.WithUnix(socket))
	default:
		t.Fatalf("no SDK client for transport %s", tr)
	}
	require.NotEmpty(t, addr, "[%s] no address exported", tr)
	client, err := quicbaas.NewClient(addr, append(opts, quicbaas.WithTLSConfig(tlsCfg))...)
	require.NoError(t, err, "[%s] build client", tr)
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("[%s] close client: %v", tr, err)
		}
	})
	caller := &ownStoreCaller{Client: client, transport: tr, bearer: bearer, tenant: namedTenant}
	if caller.overHTTP() {
		caller.baseURL = "https://" + strings.TrimPrefix(addr, "https://")
		var rt http.RoundTripper
		if tr == cli.TransportQUIC {
			h3 := &http3.Transport{TLSClientConfig: tlsCfg}
			t.Cleanup(func() {
				if err := h3.Close(); err != nil {
					t.Errorf("[%s] close HTTP/3 transport: %v", tr, err)
				}
			})
			rt = h3
		} else {
			h1 := &http.Transport{TLSClientConfig: tlsCfg}
			t.Cleanup(h1.CloseIdleConnections)
			rt = h1
		}
		caller.http = &http.Client{Transport: rt, Timeout: 30 * time.Second}
	}
	return caller
}

// TestOwnStores_RefusedCallersOnEveryTransport proves on every network
// transport that the parameter and secret stores refuse a caller without the
// verb's permission, a caller of another tenant and a call with no identity:
// no value is returned, no record is added and the owner's record keeps its
// value. The embedded client has no permission gate and no listener; its
// refusals are in pkg/server (TestOwnStores_RefusedCallersEmbedded).
func TestOwnStores_RefusedCallersOnEveryTransport(t *testing.T) {
	requireEveryTransportServed(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	baseURL := os.Getenv("QUICBAAS_REST_ADDRESS")

	tenantA, tenantB := cli.UniqueKey("osa"), cli.UniqueKey("osb")
	adminA := helpers.AuthTenantAdmin(t, baseURL, tenantA)
	adminB := helpers.AuthTenantAdmin(t, baseURL, tenantB)

	// A user of tenant A whose only role grants nothing.
	roleID := cli.UniqueKey("no-grants")
	require.NoError(t, helpers.CreateTenantRole(ctx, baseURL, tenantA, roleID, roleID, adminA))
	user, err := helpers.EnrollTenantUserIn(ctx, baseURL, tenantA, "no-grants", roleID, adminA)
	require.NoError(t, err)
	noGrants, err := helpers.NewTenantAdminSession(baseURL, user).Bearer(ctx)
	require.NoError(t, err)

	for _, tr := range everyTransport {
		t.Run(string(tr), func(t *testing.T) {
			owner := ownStoreClient(t, tr, adminA, "")
			other := ownStoreClient(t, tr, adminB, tenantA)
			ungranted := ownStoreClient(t, tr, noGrants, "")
			anonymous := ownStoreClient(t, tr, "", "")

			for _, store := range ownStores {
				t.Run(store.name, func(t *testing.T) {
					prefix := store.root + cli.UniqueKey("own") + "/"
					kept, value := prefix+"kept", cli.UniqueKey("val")
					require.NoError(t, store.put(ctx, owner, kept, value), "the owner's write")

					notFoundInOwnTenant := sdkerrors.IsNotFound
					crossTenant := sdkerrors.IsForbidden
					if !store.namesTenant {
						crossTenant = notFoundInOwnTenant
					}
					for _, caller := range []struct {
						name    string
						client  *ownStoreCaller
						refused func(error) bool
						// ownTenantOnly says writes and lists succeed in the
						// caller's own tenant instead of being refused.
						ownTenantOnly bool
					}{
						{"no permission", ungranted, sdkerrors.IsForbidden, false},
						{"another tenant", other, crossTenant, !store.namesTenant},
						{"no identity", anonymous, sdkerrors.IsUnauthorized, false},
					} {
						t.Run(caller.name, func(t *testing.T) {
							got, err := store.get(ctx, caller.client, kept)
							require.Error(t, err, "get")
							require.True(t, caller.refused(err), "get: %v", err)
							require.Empty(t, got, "get returned a value")
							require.NotContains(t, err.Error(), value, "the refusal carries the value")

							err = store.del(ctx, caller.client, kept)
							require.Error(t, err, "delete")
							require.True(t, caller.refused(err), "delete: %v", err)

							putErr := store.put(ctx, caller.client, prefix+"added", "intruder")
							overwriteErr := store.put(ctx, caller.client, kept, "intruder")
							listed, listErr := store.list(ctx, caller.client, prefix)
							if caller.ownTenantOnly {
								require.NoError(t, putErr, "a write in the caller's own tenant")
								require.NoError(t, overwriteErr, "a write in the caller's own tenant")
								require.NoError(t, listErr, "a list in the caller's own tenant")
								require.ElementsMatch(t, []string{prefix + "added", kept}, under(prefix, listed), "the caller lists its own records")
								got, err = store.get(ctx, caller.client, kept)
								require.NoError(t, err)
								require.Equal(t, "intruder", got, "the caller reads its own record")
							} else {
								for verb, err := range map[string]error{"put": putErr, "overwrite": overwriteErr, "list": listErr} {
									require.Error(t, err, verb)
									require.True(t, caller.refused(err), "%s: %v", verb, err)
								}
								require.Empty(t, listed, "list returned paths")
							}

							paths, err := store.list(ctx, owner, prefix)
							require.NoError(t, err, "the owner's list")
							require.Equal(t, []string{kept}, under(prefix, paths), "the owner's store holds only its own record")
							got, err = store.get(ctx, owner, kept)
							require.NoError(t, err, "the owner's read")
							require.Equal(t, value, got, "the owner's value is unchanged")
						})
					}
				})
			}
		})
	}
}
