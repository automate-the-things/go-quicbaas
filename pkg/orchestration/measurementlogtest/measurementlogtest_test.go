package measurementlogtest_test

import (
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/measurementlogtest"
)

// TestChainMeasurementLog_VerifiesAsANodeLog: the fixture chains entries
// exactly as the node's log does, so VerifyMeasurementLog accepts it, and a
// changed field breaks the chain.
func TestChainMeasurementLog_VerifiesAsANodeLog(t *testing.T) {
	log := measurementlogtest.ChainMeasurementLog([]orchestration.MeasurementLogEntry{
		{Kind: orchestration.MeasurementLogAnchor, Base: make([]byte, 32), PCR: 23, Bank: "sha256"},
		{Kind: orchestration.MeasurementLogLaunch, Image: "img", ImageDigest: "sha256:aa", ConfigDigest: "cfg",
			PolicyDigest: "pol", TrustLabel: "a", AllowUnsigned: "grant", PCR: 23, Bank: "sha256", Measurement: []byte{1, 2, 3}},
	})
	if err := orchestration.VerifyMeasurementLog(log); err != nil {
		t.Fatalf("VerifyMeasurementLog: %v", err)
	}
	for i := range log {
		if log[i].Sequence != uint64(i) || log[i].Chain == "" {
			t.Fatalf("entry %d: sequence %d chain %q", i, log[i].Sequence, log[i].Chain)
		}
	}
	log[1].TrustLabel = "b"
	if err := orchestration.VerifyMeasurementLog(log); err == nil {
		t.Fatal("a changed field must break the chain")
	}
}
