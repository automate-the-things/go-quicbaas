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

package tenantcleanup

import (
	"context"
	"testing"
)

func TestCallerCleansUp(t *testing.T) {
	ctx := context.Background()
	if CallerCleansUp(ctx) {
		t.Fatal("an unmarked context must leave the cleanup to the seeder")
	}
	if !CallerCleansUp(WithCallerCleanup(ctx)) {
		t.Fatal("a marked context must leave the cleanup to the caller")
	}
}
