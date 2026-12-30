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

package transparencytest_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/transparency"
	"github.com/jeremyhahn/go-quicbaas/pkg/transparency/transparencytest"
)

func TestLog_EachTenantHasIndexesOfItsOwn(t *testing.T) {
	ctx := context.Background()
	log := &transparencytest.Log{}
	list := transparency.ClusterManifest{Version: 1, Digest: "sha256:" + strings.Repeat("12", 32)}
	for i, want := range []struct {
		tenant string
		index  uint64
	}{{"acme", 0}, {"acme", 1}, {"globex", 0}} {
		receipt, err := transparency.Append(ctx, log, want.tenant, transparency.EventClusterManifest, list)
		if err != nil || receipt.Index != want.index || receipt.Log != transparencytest.LogName {
			t.Fatalf("append %d = %+v, %v, want index %d", i, receipt, err, want.index)
		}
		if got := log.Entries()[i]; got.Tenant != want.tenant || got.Receipt != receipt || transparency.DigestOf(got.Data) != receipt.Digest {
			t.Fatalf("entry %d = %+v", i, got)
		}
	}
}

func TestLog_AFailedAppendKeepsNothing(t *testing.T) {
	ctx := context.Background()
	log, down := &transparencytest.Log{}, errors.New("down")
	list := transparency.ClusterManifest{Version: 1, Digest: "sha256:" + strings.Repeat("12", 32)}
	log.Fail(down)
	if _, err := log.Append(ctx, "acme", transparency.EventClusterManifest, list); !errors.Is(err, down) {
		t.Fatalf("append = %v, want the failure", err)
	}
	log.Fail(nil)
	if _, err := log.Append(ctx, "", transparency.EventClusterManifest, list); !errors.Is(err, transparency.ErrRecord) {
		t.Fatalf("append without a tenant = %v, want ErrRecord", err)
	}
	if got := log.Entries(); len(got) != 0 {
		t.Fatalf("entries = %+v, want none", got)
	}
	if receipt, err := log.Append(ctx, "acme", transparency.EventClusterManifest, list); err != nil || receipt.Index != 0 {
		t.Fatalf("append = %+v, %v, want index 0", receipt, err)
	}
}
