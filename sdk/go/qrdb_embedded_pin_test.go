package quicbaas

import (
	"testing"

	qrdbpin "github.com/jeremyhahn/go-qrdb/pkg/pin"
)

// newTestQRDBPINBackend returns go-qrdb's in-process software PIN backend,
// held in memory only, for embedded transport fixtures. The pinned go-qrdb
// embedded transport refuses PIN-gated barrier operations without a PIN
// backend; with no SO PIN provisioned it admits them, as a fresh node does.
func newTestQRDBPINBackend(t *testing.T) QRDBPINBackend {
	t.Helper()
	b, err := qrdbpin.NewSoftwareBackend(nil, qrdbpin.DefaultHashConfig())
	if err != nil {
		t.Fatalf("pin.NewSoftwareBackend: %v", err)
	}
	return b
}
