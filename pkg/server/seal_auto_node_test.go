package server

import (
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/initmarker"
)

// idOnlyStrategy is a SealingStrategy that answers ID only; any other method
// panics on the nil embedded interface, which these tests never call.
type idOnlyStrategy struct {
	qrdbsdk.SealingStrategy
	id qrdbsdk.StrategyID
}

func (s idOnlyStrategy) ID() qrdbsdk.StrategyID { return s.id }

// TestAutoSealNodeStrategy pins which strategy the embedded node is configured
// with: only seal.strategy auto with an autodetected hardware strategy and no
// init marker switches the node from the passphrase default to that strategy.
func TestAutoSealNodeStrategy(t *testing.T) {
	tpm := idOnlyStrategy{id: xkmssdk.StrategyTPM2}
	passphrase := string(qrdbsdk.StrategyPassphrase)

	cases := []struct {
		name     string
		strategy string
		current  string
		injected qrdbsdk.SealingStrategy
		marker   string
		want     string
	}{
		{name: "auto with a TPM unseals with no person", strategy: "auto", current: passphrase, injected: tpm, want: string(xkmssdk.StrategyTPM2)},
		{name: "auto is case and space insensitive", strategy: " AUTO ", current: passphrase, injected: tpm, want: string(xkmssdk.StrategyTPM2)},
		{name: "auto without hardware starts sealed", strategy: "auto", current: passphrase, injected: nil, want: passphrase},
		{name: "auto with a software strategy is unchanged", strategy: "auto", current: passphrase, injected: idOnlyStrategy{id: qrdbsdk.StrategyNone}, want: passphrase},
		{name: "explicit passphrase is unchanged", strategy: "passphrase", current: passphrase, injected: tpm, want: passphrase},
		{name: "a non-passphrase resolution is unchanged", strategy: "auto", current: string(qrdbsdk.StrategyShamir), injected: tpm, want: string(qrdbsdk.StrategyShamir)},
		{name: "an init marker wins over autodetect", strategy: "auto", current: passphrase, injected: tpm, marker: "passphrase", want: passphrase},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.TestConfig()
			cfg.Storage.DataDir = t.TempDir()
			cfg.Seal.Enabled = true
			cfg.Seal.Strategy = tc.strategy
			if tc.marker != "" {
				if err := initmarker.Write(cfg.Storage.DataDir, &initmarker.Marker{BarrierStrategy: tc.marker}); err != nil {
					t.Fatalf("write init marker: %v", err)
				}
			}
			got, err := autoSealNodeStrategy(cfg, tc.current, tc.injected)
			if err != nil {
				t.Fatalf("autoSealNodeStrategy: %v", err)
			}
			if got != tc.want {
				t.Fatalf("autoSealNodeStrategy = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestAutoSealNodeStrategy_NilConfig verifies the nil-config guard.
func TestAutoSealNodeStrategy_NilConfig(t *testing.T) {
	got, err := autoSealNodeStrategy(nil, "passphrase", idOnlyStrategy{id: xkmssdk.StrategyTPM2})
	if err != nil || got != "passphrase" {
		t.Fatalf("nil config: got (%q, %v), want (passphrase, nil)", got, err)
	}
}
