//go:build vector && qrdb_vector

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

package embedding

import (
	"context"
	"sync/atomic"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// providerCall belongs to one embedding call through the engine's cache. The
// engine hands the caller's context to the provider, so what that context
// carries belongs to this call alone: the call's cache key, the caller's text
// that the key stands for, and whether the call reached the provider.
type providerCall struct {
	key     string
	text    string
	reached atomic.Bool
}

// providerCallKey is the context key of the providerCall of a call.
type providerCallKey struct{}

// withProviderCall returns a context that carries a new providerCall for the
// cache key key of text.
func withProviderCall(ctx context.Context, key, text string) (context.Context, *providerCall) {
	call := &providerCall{key: key, text: text}
	return context.WithValue(ctx, providerCallKey{}, call), call
}

// providerTexts marks the call that ctx belongs to as having reached the
// provider, and returns the texts the provider is to embed: each cache key of
// the call is replaced by the caller's text, so a provider never receives a key.
func providerTexts(ctx context.Context, texts []string) []string {
	call, ok := ctx.Value(providerCallKey{}).(*providerCall)
	if !ok {
		return texts
	}
	call.reached.Store(true)
	out := make([]string, len(texts))
	for i, text := range texts {
		if text == call.key {
			text = call.text
		}
		out[i] = text
	}
	return out
}

// cacheTenantKey is the context key of the tenant whose cache entries a call
// reads and writes.
type cacheTenantKey struct{}

// WithCacheTenant returns a context whose embedding calls read and write the
// cache entries of tenantID alone. The empty ID is the system tenant, which is
// also the scope of a context that carries no tenant. The caller passes an ID it
// has already checked.
func WithCacheTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, cacheTenantKey{}, tenantID)
}

// cacheTenant returns the tenant that ctx carries for the cache, or the empty
// ID of the system tenant.
func cacheTenant(ctx context.Context) string {
	tenantID, _ := ctx.Value(cacheTenantKey{}).(string)
	return tenantID
}

// providerBridgeIn adapts a qrdbsdk.EmbeddingProvider (batch-first, with model param)
// to the go-quicbaas Provider interface (single-text, no model param).
// It is used when a go-qrdb provider is retrieved from the Manager.
type providerBridgeIn struct {
	inner qrdbsdk.EmbeddingProvider
	model string // default model used when Embed is called
}

func (p *providerBridgeIn) Embed(ctx context.Context, text string) ([]float32, error) {
	result, err := p.inner.Embed(ctx, []string{text}, p.model)
	if err != nil {
		return nil, err
	}
	if len(result.Embeddings) == 0 {
		return nil, ErrInvalidInput
	}
	return result.Embeddings[0], nil
}

func (p *providerBridgeIn) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	result, err := p.inner.Embed(ctx, texts, p.model)
	if err != nil {
		return nil, err
	}
	return result.Embeddings, nil
}

func (p *providerBridgeIn) Dimensions() int { return p.inner.Dimensions() }
func (p *providerBridgeIn) MaxTokens() int  { return 0 }
func (p *providerBridgeIn) Name() string    { return p.inner.Name() }
func (p *providerBridgeIn) Close() error    { return p.inner.Close() }

// providerBridgeOut adapts a go-quicbaas Provider (single-text, no model param)
// to the qrdbsdk.EmbeddingProvider interface (batch-first, with model param).
// It is used when a go-quicbaas Provider is registered with the Manager.
type providerBridgeOut struct {
	inner Provider
}

func (p *providerBridgeOut) Embed(ctx context.Context, texts []string, _ string) (*qrdbsdk.EmbeddingResult, error) {
	texts = providerTexts(ctx, texts)

	// For a single text use Embed (preserves test hooks keyed on embedFunc).
	// For multiple texts use EmbedBatch (preserves test hooks keyed on embedBatchFunc).
	if len(texts) == 1 {
		emb, err := p.inner.Embed(ctx, texts[0])
		if err != nil {
			return nil, err
		}
		return &qrdbsdk.EmbeddingResult{
			Embeddings: [][]float32{emb},
			Model:      p.inner.Name(),
		}, nil
	}

	embeddings, err := p.inner.EmbedBatch(ctx, texts)
	if err != nil {
		return nil, err
	}
	return &qrdbsdk.EmbeddingResult{
		Embeddings: embeddings,
		Model:      p.inner.Name(),
	}, nil
}

func (p *providerBridgeOut) Dimensions() int { return p.inner.Dimensions() }
func (p *providerBridgeOut) Name() string    { return p.inner.Name() }
func (p *providerBridgeOut) Models(_ context.Context) ([]qrdbsdk.EmbeddingModelInfo, error) {
	return nil, nil
}
func (p *providerBridgeOut) Close() error { return p.inner.Close() }
