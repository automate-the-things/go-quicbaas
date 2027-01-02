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

package helpers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	qrdbrest "github.com/jeremyhahn/go-qrdb/sdk/go/transport/rest"
)

// SealPassphraseEnv names the passphrase a Docker harness initialises its
// nodes' system barriers with, and unseals them with over the API. A node reads
// no seal credential (docs/SPEC.md, node-package): with no TPM it starts sealed
// under seal.strategy auto, and the harness, acting as the operator, supplies
// the passphrase over the API.
const SealPassphraseEnv = "QUICBAAS_TEST_SEAL_PASSPHRASE"

// bootedPath is the route whose answer says a node is unsealed and booted in
// full. It is public, so it needs no credential, and it is not on the sealed
// window's allowlist: the gate of a sealed node answers it 503 before any
// handler runs.
const bootedPath = "/api/v1/version"

// livePath is the node's health route. A sealed node answers it 503 with the
// code SEALED.
const livePath = "/api/v1/health/live"

// ErrBarrierNeverInitialised reports a node that started on a data directory
// without a barrier. Only quicbaasd init, run before the node starts, makes one.
var ErrBarrierNeverInitialised = errors.New("the node's data directory was never initialised; run quicbaasd init on it before the node starts")

// unsealRetryInterval is how long UnsealSystemBarrier waits between attempts.
const unsealRetryInterval = time.Second

// SealPassphrase returns the passphrase SealPassphraseEnv names, or an error
// when it is unset.
func SealPassphrase() ([]byte, error) {
	v := os.Getenv(SealPassphraseEnv)
	if v == "" {
		return nil, fmt.Errorf("$%s is not set: the harness unseals its nodes over the API with it", SealPassphraseEnv)
	}
	return []byte(v), nil
}

// UnsealSystemBarrier brings the node at baseURL out of its sealed window over
// REST, with go-qrdb's barrier client and passphrase. A node whose barrier was
// never initialised cannot be initialised over the API, so that is an error at
// once (ErrBarrierNeverInitialised). It retries until the node has booted in
// full, or until ctx ends, and then returns the last failure. Only positive
// answers show the full boot: livePath answers 200 and bootedPath gives the
// version. A refusal is no such answer. Nor is a barrier status that says
// unsealed: it comes from the sealed window, which serves until the node hands
// over to the full server.
func UnsealSystemBarrier(ctx context.Context, client *http.Client, baseURL string, passphrase []byte) error {
	opts, err := barrierClientOptions(client, baseURL)
	if err != nil {
		return fmt.Errorf("unseal %s over the API: %w", baseURL, err)
	}
	for {
		booted := nodeBooted(ctx, client, baseURL)
		if booted == nil {
			return nil
		}
		err := unsealAttempt(ctx, opts, passphrase)
		if errors.Is(err, ErrBarrierNeverInitialised) {
			return fmt.Errorf("unseal %s over the API: %w", baseURL, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("unseal %s over the API: %w (last: %v; %v)", baseURL, ctx.Err(), booted, err)
		case <-time.After(unsealRetryInterval):
		}
	}
}

// nodeBooted returns nil when the node at baseURL answers livePath with 200 and
// bootedPath with its version, neither of which a sealed node does.
func nodeBooted(ctx context.Context, client *http.Client, baseURL string) error {
	if _, err := getOK(ctx, client, baseURL, livePath); err != nil {
		return err
	}
	body, err := getOK(ctx, client, baseURL, bootedPath)
	if err != nil {
		return err
	}
	var v struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return fmt.Errorf("GET %s: decode %q: %w", bootedPath, body, err)
	}
	if v.Version == "" {
		return fmt.Errorf("GET %s: no version in %q", bootedPath, body)
	}
	return nil
}

// getOK returns the body of the node's answer to path, which must be 200.
func getOK(ctx context.Context, client *http.Client, baseURL, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("GET %s: build request: %w", path, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("GET %s: read body: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %d: %s", path, resp.StatusCode, body)
	}
	return body, nil
}

// errNotHandedOver reports a barrier that is unsealed on a node that has not
// booted in full: the sealed window still answers until the node hands over to
// the full server, whose surface is not there yet.
var errNotHandedOver = errors.New("barrier unsealed; the node has not booted in full yet")

// unsealAttempt asks the node for its barrier status once, and unseals a sealed
// barrier. What the unseal led to is for the next attempt to see. A status that
// says unsealed is errNotHandedOver, and a barrier that was never initialised
// is ErrBarrierNeverInitialised.
func unsealAttempt(ctx context.Context, opts []qrdbtransport.Option, passphrase []byte) error {
	barrier, err := qrdbrest.New(opts...)
	if err != nil {
		return fmt.Errorf("barrier client: %w", err)
	}
	defer barrier.Close()
	if err := barrier.Connect(ctx); err != nil {
		return fmt.Errorf("barrier client: %w", err)
	}
	st, err := barrier.BarrierStatus(ctx)
	switch {
	case err != nil:
		return fmt.Errorf("barrier status: %w", err)
	case !st.Sealed:
		return errNotHandedOver
	case !st.Initialized:
		return ErrBarrierNeverInitialised
	default:
		return withoutAnswer("barrier unseal", barrier.BarrierUnseal(ctx, &qrdbtransport.BarrierUnsealRequest{
			Secret: passphrase,
		}))
	}
}

// withoutAnswer is the error of a call that carried the secret. When the node
// answered, it names the status only: the answer's text is the node's, and may
// repeat the request.
func withoutAnswer(op string, err error) error {
	if err == nil {
		return nil
	}
	var refused *qrdbtransport.RequestError
	if errors.As(err, &refused) && refused.StatusCode != 0 {
		return fmt.Errorf("%s: HTTP %d", op, refused.StatusCode)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// barrierClientOptions configures go-qrdb's REST client to trust what client
// trusts and to wait as long as it does.
func barrierClientOptions(client *http.Client, baseURL string) ([]qrdbtransport.Option, error) {
	opts := []qrdbtransport.Option{qrdbtransport.WithAddress(baseURL), qrdbtransport.WithTimeout(client.Timeout)}
	rt := client.Transport
	if retry, ok := rt.(*LeaderRetryTransport); ok {
		rt = retry.Base
	}
	switch base := rt.(type) {
	case nil:
		return opts, nil
	case *http.Transport:
		if base.TLSClientConfig != nil {
			opts = append(opts, qrdbtransport.WithTLSConfig(base.TLSClientConfig.Clone()))
		}
		return opts, nil
	case errorRoundTripper:
		return nil, base.err
	default:
		return nil, fmt.Errorf("the HTTP client's %T has no TLS configuration to take over", rt)
	}
}
