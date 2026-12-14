//go:build rest

package rest

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
)

// TestXKMSCAErrors_RestNamesMatchXKMSCA checks that the XKMS CA errors the
// rest package exported before the CA adapter moved still match the values
// the adapter returns, so callers that test against the rest names keep
// working.
func TestXKMSCAErrors_RestNamesMatchXKMSCA(t *testing.T) {
	sentinels := map[string][2]error{
		"nil request":         {ErrXKMSCANilRequest, xkmsca.ErrXKMSCANilRequest},
		"missing csr":         {ErrXKMSCAMissingCSR, xkmsca.ErrXKMSCAMissingCSR},
		"missing common name": {ErrXKMSCAMissingCommonName, xkmsca.ErrXKMSCAMissingCommonName},
		"missing serial":      {ErrXKMSCAMissingSerial, xkmsca.ErrXKMSCAMissingSerial},
	}
	for name, pair := range sentinels {
		wrapped := fmt.Errorf("call: %w", pair[1])
		if !errors.Is(wrapped, pair[0]) {
			t.Errorf("%s: errors.Is(xkmsca value, rest name) = false", name)
		}
	}

	var opErr *XKMSCAOperationError
	if !errors.As(fmt.Errorf("call: %w", &xkmsca.XKMSCAOperationError{Op: "issue", Err: errors.New("boom")}), &opErr) {
		t.Error("errors.As does not find an xkmsca operation error through the rest name")
	}
	var tenantErr *XKMSCATenantError
	if !errors.As(fmt.Errorf("call: %w", &xkmsca.XKMSCATenantError{Op: "issue", Err: errors.New("boom")}), &tenantErr) {
		t.Error("errors.As does not find an xkmsca tenant error through the rest name")
	}
	var serialErr *XKMSCAInvalidSerialError
	if !errors.As(fmt.Errorf("call: %w", &xkmsca.XKMSCAInvalidSerialError{Value: "zz"}), &serialErr) {
		t.Error("errors.As does not find an xkmsca invalid-serial error through the rest name")
	}
}
