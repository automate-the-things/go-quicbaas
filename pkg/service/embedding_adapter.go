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

package service

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/embedding"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// EmbeddingManagerAdapter wraps embedding.Manager to implement interfaces.EmbeddingManager.
// This adapter converts between embedding package types and interface package types
// to enable dependency injection without circular imports.
type EmbeddingManagerAdapter struct {
	manager *embedding.Manager
	// cacheEnabled is read once: the manager's configuration decides whether
	// it caches, and reading the stats on each call would go to the engine.
	cacheEnabled bool
}

// NewEmbeddingManagerAdapter creates a new adapter wrapping the given Manager.
func NewEmbeddingManagerAdapter(manager *embedding.Manager) *EmbeddingManagerAdapter {
	a := &EmbeddingManagerAdapter{manager: manager}
	if manager != nil {
		a.cacheEnabled = manager.GetStats().CacheEnabled
	}
	return a
}

// embeddingCacheEnabled reports whether the wrapped manager caches. It is the
// capability embeddingCacheSwitch that the service asks for.
func (a *EmbeddingManagerAdapter) embeddingCacheEnabled() bool {
	return a.cacheEnabled
}

// Embed generates an embedding for a single text using the configured provider.
func (a *EmbeddingManagerAdapter) Embed(ctx context.Context, text string) ([]float32, error) {
	tenantID, err := prepareEmbeddingTenantContext(ctx)
	if err != nil {
		return nil, err
	}
	return a.manager.Embed(embedding.WithCacheTenant(ctx, tenantID), text)
}

// EmbedWithCacheStatus generates an embedding for a single text and reports
// whether this call was answered from the cache. It is the capability
// embeddingCacheStatusReporter that the service asks for.
func (a *EmbeddingManagerAdapter) EmbedWithCacheStatus(ctx context.Context, text string) ([]float32, bool, error) {
	tenantID, err := prepareEmbeddingTenantContext(ctx)
	if err != nil {
		return nil, false, err
	}
	return a.manager.EmbedWithCacheStatus(embedding.WithCacheTenant(ctx, tenantID), text)
}

// EmbedBatch generates embeddings for multiple texts.
func (a *EmbeddingManagerAdapter) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	tenantID, err := prepareEmbeddingTenantContext(ctx)
	if err != nil {
		return nil, err
	}
	return a.manager.EmbedBatch(embedding.WithCacheTenant(ctx, tenantID), texts)
}

// Dimensions returns the dimensions of embeddings from the current provider.
func (a *EmbeddingManagerAdapter) Dimensions() (int, error) {
	return a.manager.Dimensions()
}

// GetProvider returns a provider by name, wrapped as interfaces.EmbeddingProvider.
func (a *EmbeddingManagerAdapter) GetProvider(name string) (interfaces.EmbeddingProvider, error) {
	provider, err := a.manager.GetProvider(name)
	if err != nil {
		return nil, err
	}
	// embedding.Provider implements the same interface as interfaces.EmbeddingProvider
	return provider, nil
}

// GetStats returns statistics about the embedding manager.
func (a *EmbeddingManagerAdapter) GetStats() interfaces.EmbeddingStats {
	stats := a.manager.GetStats()
	return interfaces.EmbeddingStats{
		ProvidersRegistered: stats.ProvidersRegistered,
		ProviderNames:       stats.ProviderNames,
		DefaultProvider:     stats.DefaultProvider,
		CacheEnabled:        stats.CacheEnabled,
		CacheSize:           stats.CacheSize,
		CacheHits:           stats.CacheHits,
		CacheMisses:         stats.CacheMisses,
		CacheHitRate:        stats.CacheHitRate,
	}
}

// Unwrap returns the underlying Manager for cases where direct access is needed.
func (a *EmbeddingManagerAdapter) Unwrap() *embedding.Manager {
	return a.manager
}

// Compile-time check that EmbeddingManagerAdapter implements interfaces.EmbeddingManager.
var _ interfaces.EmbeddingManager = (*EmbeddingManagerAdapter)(nil)

// Compile-time check that EmbeddingManagerAdapter reports the cache status of a call.
var _ embeddingCacheStatusReporter = (*EmbeddingManagerAdapter)(nil)

// Compile-time check that EmbeddingManagerAdapter says whether it caches.
var _ embeddingCacheSwitch = (*EmbeddingManagerAdapter)(nil)
