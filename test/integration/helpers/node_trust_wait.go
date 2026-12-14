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

package helpers

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// nodeTrustWaitBound caps how long a principal login waits for a node to
// accept the fixture-issued client certificate. A node can report healthy
// while its client-certificate trust is still being loaded.
const nodeTrustWaitBound = 120 * time.Second

// untrustedClientCertText is the TLS alert text a client sees when the
// server refuses its certificate during the handshake.
const untrustedClientCertText = "tls: unknown certificate authority"

// isUntrustedClientCertError reports whether err is a handshake in which the
// server refused the client certificate as signed by an unknown authority.
func isUntrustedClientCertError(err error) bool {
	if err == nil {
		return false
	}
	var authErr *AuthError
	if errors.As(err, &authErr) && authErr.Cause != nil {
		err = authErr.Cause
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		err = urlErr.Err
	}
	return strings.Contains(err.Error(), untrustedClientCertText)
}

// retryUntilNodeTrusts calls op, and while op fails because the node at
// baseURL refuses the fixture client certificate at the handshake, waits
// with backoff (250 ms doubling to 2 s, as retryUnavailable) and calls it
// again. It gives up when ctx is done or nodeTrustWaitBound has passed since
// the first call, returning an error that names the node and wraps the last
// failure. Any other error, or nil, is returned at once, unchanged.
func retryUntilNodeTrusts(ctx context.Context, baseURL string, op func() error) error {
	const maxBackoff = 2 * time.Second
	backoff := 250 * time.Millisecond
	start := time.Now()
	deadline := start.Add(nodeTrustWaitBound)
	attempts := 0
	for {
		err := op()
		attempts++
		if !isUntrustedClientCertError(err) {
			return err
		}
		giveUp := func() error {
			return fmt.Errorf("node %s did not accept the fixture client certificate after %d attempts in %s: %w",
				baseURL, attempts, time.Since(start).Round(time.Millisecond), err)
		}
		wait := backoff
		if remaining := time.Until(deadline); remaining <= 0 {
			return giveUp()
		} else if wait > remaining {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return giveUp()
		case <-timer.C:
		}
		if !time.Now().Before(deadline) {
			return giveUp()
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}
