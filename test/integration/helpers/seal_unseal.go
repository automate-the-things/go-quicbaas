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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// SealPassphraseEnv names the passphrase a Docker harness initialises its
// nodes' system barriers with, and unseals them with over the API. A node reads no seal
// credential (docs/SPEC.md, node-package; ruling 2112): with no TPM it starts
// sealed under seal.strategy auto, and the harness, acting as the operator,
// supplies the passphrase over the API.
const SealPassphraseEnv = "QUICBAAS_TEST_SEAL_PASSPHRASE"

// errBarrierAsksCredential reports that /api/v1/barrier/status asked for a
// credential. The sealed window serves that route to anyone and a node booted
// in full does not, so the node may have booted. The answer alone is no proof:
// nodeLive gives it.
var errBarrierAsksCredential = errors.New("barrier status asks for a credential")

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
// REST, with passphrase. A node whose barrier was never initialised cannot be
// initialised over the API, so that is an error at once
// (ErrBarrierNeverInitialised). It retries until the node is unsealed and booted or ctx ends, and then returns
// the last failure. The status route alone does not prove that the node is
// unsealed: its health route must answer 200 too, which a sealed node never
// does.
func UnsealSystemBarrier(ctx context.Context, client *http.Client, baseURL string, passphrase []byte) error {
	var last error
	for {
		st, err := barrierStatus(ctx, client, baseURL)
		switch {
		case errors.Is(err, errBarrierAsksCredential), err == nil && !st.Sealed:
			if last = nodeLive(ctx, client, baseURL); last == nil {
				return nil
			}
		case err != nil:
			last = err
		case !barrierInitialized(st):
			return fmt.Errorf("unseal %s over the API: %w", baseURL, ErrBarrierNeverInitialised)
		default:
			last = postBarrier(ctx, client, baseURL+"/api/v1/barrier/unseal", qrdbtransport.BarrierUnsealRequest{
				Secret: passphrase,
			})
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("unseal %s over the API: %w (last: %v)", baseURL, ctx.Err(), last)
		case <-time.After(unsealRetryInterval):
		}
	}
}

// barrierInitialized reports whether st's barrier was ever initialised. A
// sealed node reports that as a flag and gives no initialisation time.
func barrierInitialized(st qrdbtransport.BarrierStatusResponse) bool {
	return st.Initialized
}

func barrierStatus(ctx context.Context, client *http.Client, baseURL string) (qrdbtransport.BarrierStatusResponse, error) {
	var st qrdbtransport.BarrierStatusResponse
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/barrier/status", nil)
	if err != nil {
		return st, fmt.Errorf("barrier status %s: build request: %w", baseURL, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return st, fmt.Errorf("barrier status %s: %w", baseURL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return st, fmt.Errorf("barrier status %s: read body: %w", baseURL, err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return st, fmt.Errorf("barrier status %s: HTTP %d: %w", baseURL, resp.StatusCode, errBarrierAsksCredential)
	}
	if resp.StatusCode != http.StatusOK {
		return st, fmt.Errorf("barrier status %s: HTTP %d: %s", baseURL, resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &st); err != nil {
		return st, fmt.Errorf("barrier status %s: decode %q: %w", baseURL, body, err)
	}
	return st, nil
}

// nodeLive returns nil when the node's /api/v1/health/live answers 200. A
// sealed node answers 503 with the code SEALED there.
func nodeLive(ctx context.Context, client *http.Client, baseURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/health/live", nil)
	if err != nil {
		return fmt.Errorf("health %s: build request: %w", baseURL, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("health %s: %w", baseURL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("health %s: read body: %w", baseURL, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health %s: HTTP %d: %s", baseURL, resp.StatusCode, body)
	}
	return nil
}

func postBarrier(ctx context.Context, client *http.Client, url string, body any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("POST %s: marshal body: %w", url, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("POST %s: build request: %w", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("POST %s: %w", url, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("POST %s: HTTP %d: %s", url, resp.StatusCode, out)
	}
	return nil
}
