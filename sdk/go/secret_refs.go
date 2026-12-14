// Copyright 2026 Jeremy Hahn
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package quicbaas

import (
	"context"
	"fmt"
	"strings"

	cfgsecrets "github.com/jeremyhahn/go-quicbaas/pkg/config/secrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

// SecretValue is a resolved secret reference, as returned by
// ResolverRegistry.Resolve. It is an alias for the daemon's
// config-secrets SecretValue.
type SecretValue = cfgsecrets.SecretValue

// ResolverRegistry resolves secret references (such as
// "kms://path?ensure=true&len=N&enc=E") by URI scheme. It is an alias
// for the daemon's config-secrets ResolverRegistry.
type ResolverRegistry = cfgsecrets.ResolverRegistry

// NewSecretResolverRegistry returns a ResolverRegistry with the daemon's
// local "kms://" resolver registered over the SDK secrets client c, so a
// consumer resolves its config references with the same resolver the
// daemon uses and writes none of its own. A value with no scheme resolves
// to itself.
//
// A plain "kms://path" reference reads the whole stored payload through
// c.GetWithBytes; "kms://path?ensure=true&len=N&enc=E" generates the secret
// on first access through c.Ensure.
//
// Known limit: the MCP transport refuses both GetWithBytes and Ensure, so no
// "kms://" reference resolves over a client on the MCP transport.
//
// The copy the SDK takes of a stored payload is wiped once the resolved
// SecretValue holds its own, so SecretValue.Clear leaves no plaintext copy
// behind.
func NewSecretResolverRegistry(c SecretsClient) *ResolverRegistry {
	reg := cfgsecrets.NewResolverRegistry()
	reg.Register(sdkKMSResolver{c: c})
	return reg
}

// sdkKMSResolver resolves "kms://" references through the daemon's
// LocalKMSResolver over a fresh sdkSecretsAdapter per call, and wipes the
// adapter's copies of the stored payload once the SecretValue holds its
// own, on success and on error.
type sdkKMSResolver struct {
	c SecretsClient
}

var _ cfgsecrets.SecretResolver = sdkKMSResolver{}

// Scheme returns the scheme of the daemon's local KMS resolver.
func (r sdkKMSResolver) Scheme() string {
	return cfgsecrets.NewLocalKMSResolver(&sdkSecretsAdapter{c: r.c}).Scheme()
}

// CanResolve claims every kms:// reference, including the bare "kms://",
// so Resolve reports an empty path as an invalid URI instead of the
// registry returning it as a literal credential.
func (r sdkKMSResolver) CanResolve(raw string) bool {
	return strings.HasPrefix(raw, "kms://")
}

// Resolve resolves raw through the local KMS resolver and wipes every
// buffer the adapter allocated for it before returning.
func (r sdkKMSResolver) Resolve(ctx context.Context, raw string) (*SecretValue, error) {
	a := &sdkSecretsAdapter{c: r.c}
	defer a.wipe()
	// Over REST the hop marker makes the transport refuse a plaintext or
	// redirected hop before the bearer or the secret crosses it.
	return cfgsecrets.NewLocalKMSResolver(a).Resolve(rest.WithSecretReferenceHop(ctx), raw)
}

// sdkSecretsAdapter adapts the SDK secrets client to the config-secrets
// SecretsClient and SecretsEnsurer interfaces.
type sdkSecretsAdapter struct {
	c SecretsClient
	// held are the buffers GetSecret allocated in this resolution, wiped
	// by wipe.
	held [][]byte
}

var (
	_ cfgsecrets.SecretsClient  = (*sdkSecretsAdapter)(nil)
	_ cfgsecrets.SecretsEnsurer = (*sdkSecretsAdapter)(nil)
)

// newSecretRefBuf allocates the adapter's copy of a borrowed payload; tests replace it to observe the copy.
var newSecretRefBuf = func(n int) []byte { return make([]byte, n) }

// GetSecret returns a copy of the whole payload stored at secretID. The
// adapter keeps the copy so wipe can zero it.
func (a *sdkSecretsAdapter) GetSecret(ctx context.Context, secretID string) ([]byte, error) {
	var out []byte
	err := a.c.GetWithBytes(ctx, secretID, "", func(b []byte) error {
		out = newSecretRefBuf(len(b))
		copy(out, b)
		return nil
	})
	if err != nil {
		clear(out)
		return nil, err
	}
	a.held = append(a.held, out)
	return out, nil
}

// wipe zeroes every buffer GetSecret allocated and forgets them.
func (a *sdkSecretsAdapter) wipe() {
	for _, b := range a.held {
		clear(b)
	}
	a.held = nil
}

// EnsureSecret returns the secret at secretID, generating it with the
// given length and encoding on first access. The returned bytes are held
// so that wipe zeroes them once the value has been resolved.
func (a *sdkSecretsAdapter) EnsureSecret(ctx context.Context, secretID string, length int, encoding string) ([]byte, error) {
	resp, err := a.c.Ensure(ctx, &secrets.EnsureSecretRequest{
		Path:     secretID,
		Length:   length,
		Encoding: encoding,
	})
	if err != nil {
		return nil, err
	}
	// A nil response or one without data (a zero-valued 2xx body) must never
	// resolve to an empty credential.
	if resp == nil || len(resp.Data) == 0 {
		return nil, fmt.Errorf("ensure secret %q: the response carries no secret data", secretID)
	}
	a.held = append(a.held, resp.Data)
	return resp.Data, nil
}
