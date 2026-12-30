package server

import (
	"errors"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// ErrHardwareBarrierSealed is returned by first-boot when a hardware seal
// strategy left the system barrier sealed: first-boot never runs over it.
var ErrHardwareBarrierSealed = errors.New("system barrier is sealed under a hardware seal strategy")

// autoSealNodeStrategy returns the seal strategy the embedded qrdb node is
// configured with once the hardware seal strategy has been built.
//
// Under seal.strategy auto the config resolves to the passphrase default, so a
// node whose autodetect selected a TPM (or a virtual TPM) would still be
// configured for an operator unseal and boot sealed. A go-quicbaas node reads
// no seal credential (docs/SPEC.md, node-package), so that node must instead be
// configured with the strategy autodetect selected: its barrier then
// initializes and unseals with no person.
//
// Every other case returns current unchanged: an explicit strategy, a strategy
// taken from the init marker or an operator override, and a node with no
// hardware strategy (it starts sealed and is unsealed over the API).
func autoSealNodeStrategy(cfg *config.Config, current string, injected qrdbsdk.SealingStrategy) (string, error) {
	if cfg == nil || injected == nil {
		return current, nil
	}
	if !strings.EqualFold(strings.TrimSpace(cfg.Seal.Strategy), "auto") {
		return current, nil
	}
	if current != string(qrdbsdk.StrategyPassphrase) {
		return current, nil
	}
	id := injected.ID()
	if !isHardwareStrategy(id) {
		return current, nil
	}
	// A strategy recorded by `quicbaasd init` wins over autodetect: that
	// barrier was initialized with it, and switching would leave it sealed.
	_, _, _, fromMarker, err := resolveBarrierStrategy(cfg, cfg.Seal.StrategyExplicit)
	if err != nil {
		return "", err
	}
	if fromMarker {
		return current, nil
	}
	return string(id), nil
}
