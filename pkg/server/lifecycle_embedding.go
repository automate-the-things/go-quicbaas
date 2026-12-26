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

//go:build vector

package server

import (
	"context"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/api/errclass"
	qrdbserver "github.com/jeremyhahn/go-qrdb/pkg/server"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdkserver "github.com/jeremyhahn/go-qrdb/sdk/go/server"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/embedding"
)

// startEmbedding initializes the embedding manager if embedding configuration
// is available. The embedding manager provides vector embedding generation
// capabilities via configurable providers (ollama, voyage, openai, lmstudio).
func (s *Server) startEmbedding() error {
	// Build embedding config from RAG embedding settings or Ollama config.
	// The embedding manager uses its own Config type, so we map from
	// the server-level configuration.
	embeddingCfg, err := s.buildEmbeddingConfig()
	if err != nil {
		// Embedding is optional: an unresolvable endpoint disables it, named
		// so the operator knows which key to set.
		s.logger.WithFields(map[string]interface{}{
			"error": err.Error(),
		}).Error("Embedding upstream is not configured, so embedding support is disabled")
		return nil
	}

	s.logger.Info("Initializing embedding manager...")

	// Preflight the provider name. go-qrdb's validateManagerConfig accepts only
	// its four built-in providers as a manager's *configured default*, so a
	// provider outside that set makes NewManager fail -- and the generic
	// warning below would report it as if the backend were merely unavailable,
	// sending an operator to debug a sidecar that is running fine. Name the
	// real cause instead.
	if _, ok := qrdbManagerDefaultProviders[embeddingCfg.Provider]; !ok {
		s.logger.WithFields(map[string]interface{}{
			"provider":          embeddingCfg.Provider,
			"accepted_defaults": "openai, ollama, lmstudio, voyage",
		}).Error("Embedding provider cannot be the configured default, so embedding support is disabled. " +
			"Set rag.embedding.provider to an accepted provider and select this one per request " +
			"or through SetDefaultProvider. Tracked by go-qrdb#528.")
		return nil
	}

	// Create embedding manager
	mgr, err := embedding.NewManager(*embeddingCfg)
	if err != nil {
		// Embedding is optional - if initialization fails (e.g., provider unavailable),
		// log a warning and continue without embedding support instead of failing
		// the entire server.
		s.logger.WithFields(map[string]interface{}{
			"error":    err.Error(),
			"provider": embeddingCfg.Provider,
		}).Warn("Embedding manager initialization failed - continuing without embedding support. " +
			"Fix configuration and restart server to enable embedding features.")
		return nil
	}

	// Register the extra providers first, so that one failing does not stop the
	// configured default from registering.
	s.registerAdditionalEmbeddingProviders(mgr)

	// Register providers based on configuration
	if err := s.registerEmbeddingProviders(mgr, embeddingCfg); err != nil {
		s.logger.WithFields(map[string]interface{}{
			"error": err.Error(),
		}).Warn("Failed to register some embedding providers - continuing with available providers")
	}

	s.embeddingManager = mgr
	s.logger.WithFields(map[string]interface{}{
		"provider": embeddingCfg.Provider,
		"model":    embeddingCfg.Model,
	}).Info("Embedding manager initialized successfully")

	return nil
}

// stopEmbedding gracefully shuts down the embedding manager.
func (s *Server) stopEmbedding() error {
	if s.embeddingManager == nil {
		return nil
	}

	s.logger.Debug("Closing embedding manager...")
	if err := s.embeddingManager.Close(); err != nil {
		return api.NewOperationFailedError("close embedding manager", err)
	}

	s.embeddingManager = nil
	s.logger.Debug("Embedding manager closed")
	return nil
}

// buildEmbeddingConfig constructs an embedding.Config from the server configuration.
// It checks RAG embedding settings first, then falls back to Ollama config.
// It returns config.UpstreamEndpointMissingError when the RAG provider's
// endpoint resolves empty.
func (s *Server) buildEmbeddingConfig() (*embedding.Config, error) {
	// Check RAG embedding configuration first
	if s.config.RAG.Enabled && s.config.RAG.Embedding.Provider != "" {
		apiURL, err := s.config.RAG.Embedding.ResolveAPIURL()
		if err != nil {
			return nil, err
		}
		timeout := s.config.RAG.Embedding.Timeout
		if timeout <= 0 {
			timeout = 120
		}
		dimensions := s.config.RAG.Embedding.Dimensions
		if dimensions <= 0 {
			dimensions = 768
		}
		return &embedding.Config{
			Provider:       s.config.RAG.Embedding.Provider,
			APIURL:         apiURL,
			APIKey:         s.config.RAG.Embedding.APIKey,
			Model:          s.config.RAG.Embedding.Model,
			Dimensions:     dimensions,
			Timeout:        timeout,
			MaxBatchSize:   128,
			CacheEnabled:   true,
			CacheSize:      10000,
			CacheTTL:       3600,
			CacheCompress:  true,
			MaxRetries:     3,
			RetryBackoffMS: 1000,
		}, nil
	}

	// Fall back to the Ollama configuration, so embedding is available when the
	// vector build tag is set even without explicit RAG configuration. Merging
	// with the defaults layer fills every field the operator left unset,
	// including the base URL.
	ollamaCfg := s.config.Ollama.MergeDefaults()
	timeout := int(ollamaCfg.Timeout.Seconds())
	if timeout <= 0 {
		timeout = 120
	}
	maxRetries := ollamaCfg.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 3
	}
	retryBackoffMS := int(ollamaCfg.RetryBackoff.Milliseconds())
	if retryBackoffMS <= 0 {
		retryBackoffMS = 1000
	}
	return &embedding.Config{
		Provider:       "ollama",
		APIURL:         ollamaCfg.BaseURL,
		Model:          ollamaCfg.DefaultEmbeddingModel,
		Dimensions:     768, // Default; OllamaProvider auto-adjusts for known models
		MaxBatchSize:   128,
		Timeout:        timeout,
		CacheEnabled:   true,
		CacheSize:      10000,
		CacheTTL:       3600,
		CacheCompress:  true,
		MaxRetries:     maxRetries,
		RetryBackoffMS: retryBackoffMS,
	}, nil
}

// qrdbManagerDefaultProviders mirrors go-qrdb's validateManagerConfig allowlist
// (go-qrdb pkg/embedding/manager.go:83): the provider names it accepts as an
// embedding manager's *configured default*.
//
// RegisterProvider itself applies no such allowlist, so a provider outside this
// set -- the NPU sidecar, for one -- registers and can be selected per request
// or via SetDefaultProvider. Only naming it in configuration is blocked.
// go-qrdb#528 asks for this to be validated against the registry instead.
var qrdbManagerDefaultProviders = map[string]struct{}{
	"openai":   {},
	"ollama":   {},
	"lmstudio": {},
	"voyage":   {},
}

// embeddingProviderFactory builds an embedding provider from the resolved
// embedding configuration.
type embeddingProviderFactory func(ctx context.Context, cfg *embedding.Config) (embedding.Provider, error)

// embeddingProviderFactories maps a configured provider name to its constructor.
//
// Map-based dispatch rather than a switch: lookup is O(1) and adding a provider
// is a single entry plus a constructor, with no shared error-handling code to
// duplicate per arm.
var embeddingProviderFactories = map[string]embeddingProviderFactory{
	"ollama":                  newOllamaEmbeddingProvider,
	"voyage":                  newVoyageEmbeddingProvider,
	"openai":                  newOpenAIEmbeddingProvider,
	"lmstudio":                newLMStudioEmbeddingProvider,
	embedding.NPUProviderName: newNPUEmbeddingProvider,
}

// fallbackEmbeddingDimensions is the vector width given to an additional
// provider entry that states none and whose provider has no fixed width of its
// own. It suits the text providers, where the width follows whichever model the
// operator names and 768 is the common case.
const fallbackEmbeddingDimensions = 768

// embeddingProviderNativeDimensions records the providers whose vector width is
// a property of the provider rather than a choice the operator makes, so an
// entry that omits `dimensions` gets a width that can actually work.
//
// Only the NPU qualifies today: it serves one exported model,
// all-MiniLM-L6-v2, and cross-checks the width the sidecar declares against its
// own configured width, rejecting every response that disagrees. Handing it the
// generic 768 therefore does not produce a merely suboptimal provider, it
// produces one that fails closed on every request.
var embeddingProviderNativeDimensions = map[string]int{
	embedding.NPUProviderName: embedding.DefaultNPUDimensions,
}

// defaultEmbeddingDimensionsFor returns the width to apply to an entry that
// omits one. An explicitly configured width always wins; this only fills a gap.
func defaultEmbeddingDimensionsFor(provider string) int {
	if dimensions, ok := embeddingProviderNativeDimensions[provider]; ok {
		return dimensions
	}
	return fallbackEmbeddingDimensions
}

// embeddingProviderDefaultModels records the model each provider's
// constructor applies when its configuration names none, so the go-qrdb
// embedding adapter reports and accepts the model the provider really uses.
var embeddingProviderDefaultModels = map[string]string{
	"ollama":                  embedding.DefaultOllamaConfig().Model,
	"lmstudio":                embedding.DefaultLMStudioConfig().Model,
	"openai":                  embedding.ModelTextEmbedding3Small,
	"voyage":                  embedding.DefaultConfig().Model, // DefaultConfig is Voyage's
	embedding.NPUProviderName: embedding.DefaultNPUModel,
}

// effectiveEmbeddingModel returns the configured model, or the provider's
// default when the configuration names none.
func effectiveEmbeddingModel(cfg *embedding.Config) string {
	if cfg.Model != "" {
		return cfg.Model
	}
	return embeddingProviderDefaultModels[cfg.Provider]
}

// newOllamaEmbeddingProvider builds the Ollama provider, which remains the
// default embedding backend.
func newOllamaEmbeddingProvider(_ context.Context, cfg *embedding.Config) (embedding.Provider, error) {
	return embedding.NewOllamaProvider(embedding.OllamaConfig{
		BaseURL:      cfg.APIURL,
		Model:        cfg.Model,
		Dimensions:   cfg.Dimensions,
		Timeout:      time.Duration(cfg.Timeout) * time.Second,
		MaxRetries:   cfg.MaxRetries,
		RetryBackoff: time.Duration(cfg.RetryBackoffMS) * time.Millisecond,
	})
}

// newVoyageEmbeddingProvider builds the Voyage AI provider.
func newVoyageEmbeddingProvider(_ context.Context, cfg *embedding.Config) (embedding.Provider, error) {
	return embedding.NewVoyageProvider(*cfg)
}

// newOpenAIEmbeddingProvider builds the OpenAI provider.
func newOpenAIEmbeddingProvider(_ context.Context, cfg *embedding.Config) (embedding.Provider, error) {
	return embedding.NewOpenAIProvider(*cfg)
}

// newLMStudioEmbeddingProvider builds the LM Studio provider.
func newLMStudioEmbeddingProvider(_ context.Context, cfg *embedding.Config) (embedding.Provider, error) {
	return embedding.NewLMStudioProvider(embedding.LMStudioConfig{
		BaseURL:        cfg.APIURL,
		Model:          cfg.Model,
		Dimensions:     cfg.Dimensions,
		Timeout:        cfg.Timeout,
		MaxRetries:     cfg.MaxRetries,
		RetryBackoffMS: cfg.RetryBackoffMS,
	})
}

// newNPUEmbeddingProvider builds the NPU provider, which reaches an OpenVINO
// sidecar over HTTP.
//
// The sidecar owns the device, so nothing here links a vendor runtime and the
// NPU may live on a different host from the daemon. APIURL is the sidecar
// endpoint; when it is empty the provider's own default applies.
func newNPUEmbeddingProvider(ctx context.Context, cfg *embedding.Config) (embedding.Provider, error) {
	npuCfg := embedding.DefaultNPUConfig()
	if cfg.APIURL != "" {
		npuCfg.BaseURL = cfg.APIURL
	}
	if cfg.Model != "" {
		npuCfg.Model = cfg.Model
	}
	if cfg.Dimensions > 0 {
		npuCfg.Dimensions = cfg.Dimensions
	}
	if cfg.Timeout > 0 {
		npuCfg.Timeout = time.Duration(cfg.Timeout) * time.Second
	}
	if cfg.MaxBatchSize > 0 {
		npuCfg.MaxBatchSize = cfg.MaxBatchSize
	}
	// A plain key in configuration is supported for parity with the other
	// providers; an inference.SecretRef is the preferred path and is set by
	// callers constructing the provider directly.
	npuCfg.APIKey = cfg.APIKey

	return embedding.NewNPUProvider(ctx, npuCfg)
}

// registerAdditionalEmbeddingProviders registers every provider listed under
// rag.embedding.additional.
//
// This is the path by which a provider go-qrdb will not accept as a manager
// default -- "npu", served by the OpenVINO sidecar -- becomes registered and
// therefore selectable per request or promotable to the service default. Without
// it the provider would exist in the binary and be unreachable at runtime.
//
// A failure here is logged and skipped rather than fatal: an unreachable extra
// provider must not take down the embedding subsystem that the default provider
// is serving perfectly well.
func (s *Server) registerAdditionalEmbeddingProviders(mgr *embedding.Manager) {
	for _, extra := range s.buildAdditionalEmbeddingConfigs() {
		if err := s.registerEmbeddingProviders(mgr, extra); err != nil {
			s.logger.WithFields(map[string]interface{}{
				"error":    err.Error(),
				"provider": extra.Provider,
			}).Warn("Failed to register an additional embedding provider - continuing without it")
			continue
		}
		s.logger.WithFields(map[string]interface{}{
			"provider": extra.Provider,
			"api_url":  extra.APIURL,
		}).Info("Registered an additional embedding provider")
	}
}

// buildAdditionalEmbeddingConfigs maps rag.embedding.additional onto the
// embedding package's config type, filling in defaults so an entry only has to
// name what differs. The vector width defaults per provider rather than
// globally -- see embeddingProviderNativeDimensions.
func (s *Server) buildAdditionalEmbeddingConfigs() []*embedding.Config {
	if !s.config.RAG.Enabled || len(s.config.RAG.Embedding.Additional) == 0 {
		return nil
	}

	out := make([]*embedding.Config, 0, len(s.config.RAG.Embedding.Additional))
	for _, extra := range s.config.RAG.Embedding.Additional {
		if extra.Provider == "" {
			s.logger.Warn("Skipping an embedding.additional entry with no provider name")
			continue
		}

		timeout := extra.Timeout
		if timeout <= 0 {
			timeout = 120
		}
		dimensions := extra.Dimensions
		if dimensions <= 0 {
			dimensions = defaultEmbeddingDimensionsFor(extra.Provider)
		}

		out = append(out, &embedding.Config{
			Provider:       extra.Provider,
			APIURL:         extra.APIURL,
			APIKey:         extra.APIKey,
			Model:          extra.Model,
			Dimensions:     dimensions,
			Timeout:        timeout,
			MaxBatchSize:   128,
			CacheEnabled:   true,
			CacheSize:      10000,
			CacheTTL:       3600,
			CacheCompress:  true,
			MaxRetries:     3,
			RetryBackoffMS: 1000,
		})
	}
	return out
}

// registerEmbeddingProviders registers the configured embedding provider with
// the manager.
func (s *Server) registerEmbeddingProviders(mgr *embedding.Manager, cfg *embedding.Config) error {
	factory, ok := embeddingProviderFactories[cfg.Provider]
	if !ok {
		return &api.UnknownProviderError{Provider: cfg.Provider}
	}

	// Only credential resolution consults the context, and no resolver is wired
	// at server start, so a background context is sufficient here.
	provider, err := factory(context.Background(), cfg)
	if err != nil {
		s.logger.WithFields(map[string]interface{}{
			"error":    err.Error(),
			"provider": cfg.Provider,
		}).Warn("Failed to create embedding provider")
		return &api.OperationFailedError{
			Operation: "create " + cfg.Provider + " provider",
			Cause:     err,
		}
	}

	if err := mgr.RegisterProvider(cfg.Provider, provider); err != nil {
		return &api.OperationFailedError{
			Operation: "register " + cfg.Provider + " provider",
			Cause:     err,
		}
	}

	if s.qrdbEmbeddingSvc != nil {
		// A provider that wraps a native go-qrdb provider is served by that
		// native provider unfiltered; one without a native counterpart (the
		// NPU) is served with its one configured model.
		var svcProvider qrdbservice.EmbeddingProvider = &qrdbEmbeddingProvider{p: provider, model: effectiveEmbeddingModel(cfg)}
		if native, ok := provider.(embedding.QRDBServiceProvider); ok {
			svcProvider = native.QRDBServiceProvider()
		}
		if err := s.qrdbEmbeddingSvc.RegisterProvider(cfg.Provider, svcProvider); err != nil {
			return &api.OperationFailedError{
				Operation: "register " + cfg.Provider + " go-qrdb embedding provider",
				Cause:     err,
			}
		}
	}

	return nil
}

// qrdbEmbeddingServerOptions composes go-qrdb's embedding service into the
// node's server options. The service is created once, with the configured
// provider as its default; providers are registered into it later, when the
// embedding manager registers them. It returns nil when no embedding
// configuration resolves.
func (s *Server) qrdbEmbeddingServerOptions() []qrdbsdkserver.ServerOption {
	if s.qrdbEmbeddingSvc == nil {
		cfg, err := s.buildEmbeddingConfig()
		if err != nil {
			s.logger.WithFields(map[string]interface{}{
				"error": err.Error(),
			}).Warn("Embedding upstream is not configured, so go-qrdb's embedding routes are not served")
			return nil
		}
		s.qrdbEmbeddingSvc = qrdbservice.NewEmbeddingService(qrdbservice.WithDefaultProvider(cfg.Provider))
	}
	return []qrdbsdkserver.ServerOption{qrdbserver.WithEmbedding(s.qrdbEmbeddingSvc)}
}

// qrdbModelNotServedError refuses a go-qrdb embedding request for a model the
// provider does not serve. It wraps the *api.InvalidInputError that describes
// the refusal.
type qrdbModelNotServedError struct {
	cause *api.InvalidInputError
}

// Error returns the message of the wrapped InvalidInputError.
func (e *qrdbModelNotServedError) Error() string { return e.cause.Error() }

// Unwrap returns the wrapped *api.InvalidInputError.
func (e *qrdbModelNotServedError) Unwrap() error { return e.cause }

// ErrorClass reports go-qrdb's InvalidArgument class, so the native
// transports answer 400 / InvalidArgument instead of an internal error.
func (e *qrdbModelNotServedError) ErrorClass() errclass.Class { return errclass.InvalidArgument }

// qrdbEmbeddingProvider adapts a quicbaas embedding provider to go-qrdb's
// service-layer EmbeddingProvider. It serves only providers without a native
// go-qrdb counterpart (the NPU), each with the one model it is configured
// with; a provider wrapping a native go-qrdb provider is registered through
// embedding.QRDBServiceProvider instead.
type qrdbEmbeddingProvider struct {
	p     embedding.Provider
	model string
}

var _ qrdbservice.EmbeddingProvider = (*qrdbEmbeddingProvider)(nil)

// Embed embeds texts with the wrapped provider's configured model. An empty
// model, or the configured one, is served; any other model is refused with a
// qrdbModelNotServedError of go-qrdb's InvalidArgument class rather than
// answered with the configured model's vectors.
func (a *qrdbEmbeddingProvider) Embed(ctx context.Context, texts []string, model string) (*qrdbservice.EmbeddingResult, error) {
	if model != "" && model != a.model {
		return nil, &qrdbModelNotServedError{cause: &api.InvalidInputError{Message: "embedding provider " + a.p.Name() + " serves only model " + a.model + ", not " + model}}
	}
	vecs, err := a.p.EmbedBatch(ctx, texts)
	if err != nil {
		return nil, err
	}
	return &qrdbservice.EmbeddingResult{Embeddings: vecs, Model: a.model}, nil
}

// Models reports the single model the wrapped provider is configured with.
func (a *qrdbEmbeddingProvider) Models(_ context.Context) ([]qrdbservice.ModelInfo, error) {
	return []qrdbservice.ModelInfo{{Name: a.model, Dimensions: a.p.Dimensions(), MaxTokens: a.p.MaxTokens()}}, nil
}

// DefaultModel reports the one model the wrapped provider is configured
// with, the model Embed serves for an empty model.
func (a *qrdbEmbeddingProvider) DefaultModel() string {
	return a.model
}

// Close returns nil: the quicbaas embedding manager owns the provider's
// lifetime and closes it in stopEmbedding.
func (a *qrdbEmbeddingProvider) Close() error {
	return nil
}
