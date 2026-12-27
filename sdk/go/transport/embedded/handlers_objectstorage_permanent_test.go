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

package embedded

import (
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// The embedded conversion carries the service's delete outcome, read without
// naming a field the SDK's declared root release does not have.
func TestConvertSvcDeleteObjectResponse_CarriesPermanent(t *testing.T) {
	for _, permanent := range []bool{true, false} {
		got := convertSvcDeleteObjectResponse(&service.DeleteObjectResponse{Key: "docs:a", Success: true, Permanent: permanent})
		if got.Permanent != permanent || got.Key != "docs:a" || !got.Success {
			t.Errorf("Permanent=%v: got %+v", permanent, got)
		}
	}
	if convertSvcDeleteObjectResponse(nil) != nil {
		t.Error("a nil service response converts to nil")
	}
}
