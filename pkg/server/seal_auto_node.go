package server

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// ErrHardwareBarrierSealed is returned by first-boot when a hardware seal
// strategy left the system barrier sealed: first-boot never runs over it.
var ErrHardwareBarrierSealed = errors.New("system barrier is sealed under a hardware seal strategy")

// RecordedStrategyUnavailableError reports that a barrier was initialized with
// a seal strategy this node could not build under seal.strategy auto. The node
// stays sealed: no other strategy is chosen in its place.
type RecordedStrategyUnavailableError struct {
	// Strategy is the seal strategy the barrier's stored root key names.
	Strategy qrdbsdk.StrategyID
}

// Error implements the error interface.
func (e *RecordedStrategyUnavailableError) Error() string {
	return "seal strategy: the barrier was initialized with " + string(e.Strategy) +
		", which seal.strategy auto did not make available on this node; " +
		"the node stays sealed and no other strategy is used"
}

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
	if !isAutoSealStrategy(cfg) {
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

// isAutoSealStrategy reports whether the configured seal strategy is auto.
func isAutoSealStrategy(cfg *config.Config) bool {
	return cfg != nil && strings.EqualFold(strings.TrimSpace(cfg.Seal.Strategy), "auto")
}

// holdUnusedSealStrategy keeps the seal strategy auto built out of the node
// when the node is configured with another, recorded one: the node builder
// initializes a new barrier with whatever strategy it is given. The strategy
// stays open, because the PIN backend may share its TPM, and is closed by
// closeHeldSealStrategy.
func (s *Server) holdUnusedSealStrategy(nodeStrategy string) {
	if s.sealStrategy == nil || !isAutoSealStrategy(s.config) || string(s.sealStrategy.ID()) == nodeStrategy {
		return
	}
	s.heldSealStrategy = s.sealStrategy
	s.sealStrategy = nil
}

// closeHeldSealStrategy closes the strategy holdUnusedSealStrategy kept. It is
// a no-op when none is held.
func (s *Server) closeHeldSealStrategy() error {
	if s.heldSealStrategy == nil {
		return nil
	}
	strategy := s.heldSealStrategy
	s.heldSealStrategy = nil
	// Same instance as inside the strategy -- never closed separately.
	s.sealTPM2Backend = nil
	return strategy.Close()
}

// recordedStrategyUnavailable returns a RecordedStrategyUnavailableError when,
// under seal.strategy auto, the stored root key of the embedded node names a
// hardware strategy the node was not given, and nil otherwise.
func (s *Server) recordedStrategyUnavailable(ctx context.Context) error {
	node := s.getQRDBNode()
	if node == nil || !isAutoSealStrategy(s.config) {
		return nil
	}
	registry := node.BarrierRegistry()
	if registry == nil || registry.SystemBarrier() == nil {
		return nil
	}
	barrier := registry.SystemBarrier()
	recorded := barrier.PersistedStrategy(ctx)
	if !isHardwareStrategy(recorded) {
		return nil
	}
	if _, given := barrier.Strategies()[recorded]; given {
		return nil
	}
	return &RecordedStrategyUnavailableError{Strategy: recorded}
}

// logRecordedStrategyUnavailable logs recordedStrategyUnavailable, if any.
func (s *Server) logRecordedStrategyUnavailable(ctx context.Context) {
	if err := s.recordedStrategyUnavailable(ctx); err != nil {
		s.logger.WithError(err).Error("the embedded node stays sealed")
	}
}

// dataPlaneSealStrategies returns the hardware strategies of the data-plane
// barrier and the strategy it is configured with. No strategies means the
// caller builds the configured one, which is then a software strategy.
//
// Under seal.strategy auto the strategy the barrier was initialized with
// decides: the one its stored root key names, or the init marker's while there
// is no root key. The root key comes first because a re-wrap changes it and
// not the marker. Only a barrier with no record gets the strategy auto finds.
//
// A recorded hardware strategy auto did not find is logged and replaced by a
// software placeholder. That barrier stays sealed: unseal looks up the recorded
// strategy, and initialize refuses a stored root key. It is not an error,
// because the stores open in plaintext when there is no barrier.
func dataPlaneSealStrategies(
	cfg *config.Config,
	logger *slog.Logger,
	backend qrdbsdk.StorageBackend,
	rootKeyPath string,
	resolved qrdbsdk.StrategyID,
	fromMarker bool,
) ([]qrdbsdk.SealingStrategy, qrdbsdk.StrategyID, error) {
	if !isAutoSealStrategy(cfg) {
		strategies, err := buildHardwareSealStrategies(cfg)
		return strategies, resolved, err
	}

	recorded, stored := storedRootKeyStrategy(logger, backend, rootKeyPath)
	if !stored && !fromMarker {
		strategies, buildErr := buildHardwareSealStrategies(cfg)
		return strategies, resolved, buildErr
	}
	if recorded == "" {
		// The marker decides. A stored root key that names no strategy also
		// ends here: no software strategy opens it, and auto adds no other.
		return nil, resolved, nil
	}
	if !isHardwareStrategy(recorded) {
		return nil, recorded, nil
	}

	strategies, buildErr := buildHardwareSealStrategies(cfg)
	if buildErr == nil && len(strategies) == 1 && strategies[0].ID() == recorded {
		return strategies, recorded, nil
	}
	for _, unused := range strategies {
		buildErr = errors.Join(buildErr, unused.Close())
	}
	logger.Error("the data-plane barrier stays sealed",
		slog.Any("error", errors.Join(&RecordedStrategyUnavailableError{Strategy: recorded}, buildErr)))
	return []qrdbsdk.SealingStrategy{qrdbsdk.NewDeferredSoftwareStrategy()}, recorded, nil
}

// storedRootKeyStrategy reads the strategy that sealed the root key stored in
// backend. stored reports whether there is a root key at all; the strategy is
// empty when there is none or it cannot be read. A store that does not answer
// counts as one with a root key, so nothing treats it as a fresh data dir.
func storedRootKeyStrategy(
	logger *slog.Logger,
	backend qrdbsdk.StorageBackend,
	rootKeyPath string,
) (strategy qrdbsdk.StrategyID, stored bool) {
	ctx := context.Background()
	stored, err := backend.Exists(ctx, rootKeyPath)
	if err != nil {
		logger.Error("read the data-plane root key", slog.Any("error", err))
		return "", true
	}
	if !stored {
		return "", false
	}
	// Never closed: closing a barrier closes the backend, which the caller owns.
	reader, err := qrdbsdk.NewStorageBarrier(logger, backend,
		qrdbsdk.BarrierConfig{RootKeyPath: rootKeyPath}, qrdbsdk.NewDeferredSoftwareStrategy())
	if err != nil {
		logger.Error("read the data-plane root key", slog.Any("error", err))
		return "", true
	}
	return reader.PersistedStrategy(ctx), true
}
