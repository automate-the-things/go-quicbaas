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

package secretsresolver

import (
	"context"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/config/secrets"
)

// secretString returns the plaintext a resolved SecretValue holds, for the
// assertions that compare it. The pinned go-qrdb's SecretValue keeps its
// plaintext in an enclave and has no String accessor; WithBytes is the only
// way to read it. It takes no *testing.T so it can run inside a goroutine; a
// read failure comes back as a marker string that fails the assertion.
func secretString(v *secrets.SecretValue) string {
	if v == nil {
		return ""
	}
	var s string
	if err := v.WithBytes(context.Background(), func(b []byte) error {
		s = string(b)
		return nil
	}); err != nil {
		return fmt.Sprintf("<secret read failed: %v>", err)
	}
	return s
}
