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

// Package tenantcleanup says who removes what a failed step of a tenant
// creation wrote: the seeder that wrote it, or the creation that called it.
package tenantcleanup

import "context"

type callerCleanupKey struct{}

// WithCallerCleanup marks ctx as a tenant creation that can be resumed: its
// caller removes what a failed seed leaves. Another node may have taken the
// creation over meanwhile and found the seeded records in place, so a seeder
// that removed them itself would leave that node's tenant without them.
func WithCallerCleanup(ctx context.Context) context.Context {
	return context.WithValue(ctx, callerCleanupKey{}, true)
}

// CallerCleansUp reports whether a failed seed under ctx must leave what it
// wrote to its caller.
func CallerCleansUp(ctx context.Context) bool {
	owned, _ := ctx.Value(callerCleanupKey{}).(bool)
	return owned
}
