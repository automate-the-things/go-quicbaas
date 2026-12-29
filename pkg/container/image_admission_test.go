// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package container

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// testImageSignature is signature material for testDigest. The test
// runtimes verify it with acceptingImageVerifier; the Verifier's real
// go-xkms check is tested in pkg/service.
func testImageSignature() *ImageSignature {
	return &ImageSignature{
		Digest:         testDigest,
		Signature:      []byte{0x01},
		SignerChainPEM: [][]byte{{0x01}},
	}
}

func TestUnsignedImageGrants(t *testing.T) {
	grants := UnsignedImageGrants{"tenant-a/legacy": "tenant-a/legacy-ci", "tenant-a/empty": ""}
	ctxA := tenantctx.WithTenant(t.Context(), "tenant-a")
	if grant, ok := grants.AllowUnsigned(ctxA, &ContainerSpec{TrustLabel: "legacy"}); !ok || grant != "tenant-a/legacy-ci" {
		t.Fatalf("legacy label: got %q %v", grant, ok)
	}
	for name, tc := range map[string]struct {
		ctx  context.Context
		spec *ContainerSpec
	}{
		"Nil":         {ctxA, nil},
		"NoLabel":     {ctxA, &ContainerSpec{}},
		"Ungranted":   {ctxA, &ContainerSpec{TrustLabel: "other"}},
		"EmptyGrant":  {ctxA, &ContainerSpec{TrustLabel: "empty"}},
		"CrossTenant": {tenantctx.WithTenant(t.Context(), "tenant-b"), &ContainerSpec{TrustLabel: "legacy"}},
		"NoTenant":    {t.Context(), &ContainerSpec{TrustLabel: "legacy"}},
	} {
		if _, ok := grants.AllowUnsigned(tc.ctx, tc.spec); ok {
			t.Errorf("%s: must not be granted", name)
		}
	}

	bare := UnsignedImageGrants{"legacy": "legacy-ci"}
	if _, ok := bare.AllowUnsigned(ctxA, &ContainerSpec{TrustLabel: "legacy"}); ok {
		t.Error("a grant keyed by the bare trust label must admit nothing")
	}
}
