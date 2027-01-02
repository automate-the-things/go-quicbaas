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
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// fakeProviderError is a typed error returned by fakeProvider to verify error
// propagation through the bridge and manager.
type fakeProviderError struct{ msg string }

func (e *fakeProviderError) Error() string { return e.msg }

// fakeProvider is an in-memory implementation of the go-quicbaas Provider
// interface used to drive the Manager and bridge code paths without any network
// access. It records which methods were invoked so tests can assert that the
// distinct single-text and batch hooks are honoured.
type fakeProvider struct {
	name        string
	dims        int
	embedCalls  int
	batchCalls  int
	embedErr    error
	batchErr    error
	closeErr    error
	emptyResult bool
}

func (f *fakeProvider) Embed(_ context.Context, text string) ([]float32, error) {
	f.embedCalls++
	if f.embedErr != nil {
		return nil, f.embedErr
	}
	if f.emptyResult {
		return []float32{}, nil
	}
	return []float32{float32(len(text)), 1, 2}, nil
}

func (f *fakeProvider) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	f.batchCalls++
	if f.batchErr != nil {
		return nil, f.batchErr
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = []float32{float32(len(t)), 3, 4}
	}
	return out, nil
}

func (f *fakeProvider) Dimensions() int { return f.dims }
func (f *fakeProvider) MaxTokens() int  { return 100 }
func (f *fakeProvider) Name() string {
	if f.name == "" {
		return "fake"
	}
	return f.name
}
func (f *fakeProvider) Close() error { return f.closeErr }

// validManagerConfig returns a Config that passes go-qrdb's manager validation
// for an Ollama provider (no API key required).
func validManagerConfig() Config {
	return Config{
		Provider:     "ollama",
		APIURL:       "http://localhost:11434",
		Model:        "nomic-embed-text",
		Dimensions:   768,
		MaxBatchSize: 8,
		Timeout:      30,
		CacheEnabled: false,
	}
}

// newManagerWithFake builds a Manager whose default provider name matches the
// registered fakeProvider, exercising the round trip through providerBridgeOut.
func newManagerWithFake(t *testing.T, fp *fakeProvider) *Manager {
	t.Helper()
	cfg := validManagerConfig()
	m, err := NewManager(cfg)
	require.NoError(t, err)
	require.NoError(t, m.RegisterProvider(cfg.Provider, fp))
	t.Cleanup(func() { _ = m.Close() })
	return m
}

// =============================================================================
// NewManager
// =============================================================================

func TestNewManager_Success(t *testing.T) {
	m, err := NewManager(validManagerConfig())
	require.NoError(t, err)
	require.NotNil(t, m)
	_ = m.Close()
}

func TestNewManager_InvalidConfig(t *testing.T) {
	_, err := NewManager(Config{}) // empty provider
	require.Error(t, err)
	assert.ErrorIs(t, err, qrdbsdk.ErrEmbeddingProviderRequired)
}

func TestNewManager_WithCache(t *testing.T) {
	cfg := validManagerConfig()
	cfg.CacheEnabled = true
	cfg.CacheSize = 16
	m, err := NewManager(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })

	stats := m.GetStats()
	assert.True(t, stats.CacheEnabled)
}

// =============================================================================
// RegisterProvider / GetProvider
// =============================================================================

func TestManager_RegisterAndGetProvider(t *testing.T) {
	fp := &fakeProvider{name: "ollama", dims: 768}
	m := newManagerWithFake(t, fp)

	got, err := m.GetProvider("ollama")
	require.NoError(t, err)
	// GetProvider unwraps the bridgeOut wrapper so the original instance returns.
	assert.Same(t, fp, got)
}

func TestManager_GetProvider_NotFound(t *testing.T) {
	m, err := NewManager(validManagerConfig())
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })

	_, err = m.GetProvider("missing")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrProviderNotFound)
}

func TestManager_RegisterProvider_NilInner(t *testing.T) {
	m := &Manager{} // inner is nil
	err := m.RegisterProvider("x", &fakeProvider{})
	assert.ErrorIs(t, err, ErrProviderNotFound)
}

func TestManager_GetProvider_NilInner(t *testing.T) {
	m := &Manager{}
	_, err := m.GetProvider("x")
	assert.ErrorIs(t, err, ErrProviderNotFound)
}

// TestManager_GetProvider_NativeProvider exercises the providerBridgeIn path by
// registering a native go-qrdb provider (not a go-quicbaas Provider) directly
// into the underlying manager.
func TestManager_GetProvider_NativeProvider(t *testing.T) {
	cfg := validManagerConfig()
	m, err := NewManager(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })

	native := &nativeQRDBProvider{dims: 12}
	require.NoError(t, m.inner.RegisterProvider(cfg.Provider, native))

	got, err := m.GetProvider(cfg.Provider)
	require.NoError(t, err)
	_, isBridgeIn := got.(*providerBridgeIn)
	assert.True(t, isBridgeIn, "native provider should be wrapped in providerBridgeIn")
	assert.Equal(t, 12, got.Dimensions())
	assert.Equal(t, "native", got.Name())
	assert.Equal(t, 0, got.MaxTokens())
}

// =============================================================================
// Embed / EmbedBatch
// =============================================================================

func TestManager_Embed_Success(t *testing.T) {
	fp := &fakeProvider{name: "ollama", dims: 3}
	m := newManagerWithFake(t, fp)

	vec, err := m.Embed(context.Background(), "hello")
	require.NoError(t, err)
	require.Len(t, vec, 3)
	assert.Equal(t, 1, fp.embedCalls, "single Embed should call the single-text hook")
}

func TestManager_Embed_Error(t *testing.T) {
	fp := &fakeProvider{name: "ollama", embedErr: &fakeProviderError{msg: "embed failed"}}
	m := newManagerWithFake(t, fp)

	_, err := m.Embed(context.Background(), "hello")
	require.Error(t, err)
	var fe *fakeProviderError
	assert.True(t, errors.As(err, &fe))
}

func TestManager_Embed_NilInner(t *testing.T) {
	m := &Manager{}
	_, err := m.Embed(context.Background(), "x")
	assert.ErrorIs(t, err, ErrProviderNotFound)
}

func TestManager_EmbedBatch_Success(t *testing.T) {
	fp := &fakeProvider{name: "ollama"}
	m := newManagerWithFake(t, fp)

	out, err := m.EmbedBatch(context.Background(), []string{"a", "bb", "ccc"})
	require.NoError(t, err)
	require.Len(t, out, 3)
	assert.Equal(t, 1, fp.batchCalls, "batch path must use the EmbedBatch hook")
	assert.Equal(t, 0, fp.embedCalls)
}

func TestManager_EmbedBatch_EmptyInput(t *testing.T) {
	fp := &fakeProvider{name: "ollama"}
	m := newManagerWithFake(t, fp)

	_, err := m.EmbedBatch(context.Background(), nil)
	assert.ErrorIs(t, err, ErrInvalidInput)
}

func TestManager_EmbedBatch_ProviderError(t *testing.T) {
	fp := &fakeProvider{name: "ollama", batchErr: &fakeProviderError{msg: "batch failed"}}
	m := newManagerWithFake(t, fp)

	_, err := m.EmbedBatch(context.Background(), []string{"a", "b"})
	require.Error(t, err)
	var fe *fakeProviderError
	assert.True(t, errors.As(err, &fe))
}

func TestManager_EmbedBatch_NilInner(t *testing.T) {
	m := &Manager{}
	_, err := m.EmbedBatch(context.Background(), []string{"a"})
	assert.ErrorIs(t, err, ErrProviderNotFound)
}

func TestManager_EmbedBatch_ProviderNotRegistered(t *testing.T) {
	m, err := NewManager(validManagerConfig())
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })

	// No provider registered under the configured name.
	_, err = m.EmbedBatch(context.Background(), []string{"a"})
	assert.ErrorIs(t, err, ErrProviderNotFound)
}

// TestManager_EmbedBatch_NativeProvider drives the EmbedBatch path through a
// native go-qrdb provider (the non-bridgeOut branch).
func TestManager_EmbedBatch_NativeProvider(t *testing.T) {
	cfg := validManagerConfig()
	m, err := NewManager(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })

	require.NoError(t, m.inner.RegisterProvider(cfg.Provider, &nativeQRDBProvider{dims: 2}))

	out, err := m.EmbedBatch(context.Background(), []string{"a", "b"})
	require.NoError(t, err)
	require.Len(t, out, 2)
	assert.Len(t, out[0], 2)
}

// =============================================================================
// Dimensions / GetStats / Close
// =============================================================================

func TestManager_Dimensions_Success(t *testing.T) {
	fp := &fakeProvider{name: "ollama", dims: 768}
	m := newManagerWithFake(t, fp)

	d, err := m.Dimensions()
	require.NoError(t, err)
	assert.Equal(t, 768, d)
}

func TestManager_Dimensions_NilInner(t *testing.T) {
	m := &Manager{}
	d, err := m.Dimensions()
	assert.Equal(t, 0, d)
	assert.ErrorIs(t, err, ErrProviderNotFound)
}

func TestManager_GetStats_Success(t *testing.T) {
	fp := &fakeProvider{name: "ollama"}
	m := newManagerWithFake(t, fp)

	stats := m.GetStats()
	assert.Equal(t, 1, stats.ProvidersRegistered)
	assert.Equal(t, "ollama", stats.DefaultProvider)
	assert.Contains(t, stats.ProviderNames, "ollama")
}

func TestManager_GetStats_NilInner(t *testing.T) {
	m := &Manager{}
	assert.Equal(t, Stats{}, m.GetStats())
}

func TestManager_Close_Success(t *testing.T) {
	fp := &fakeProvider{name: "ollama"}
	cfg := validManagerConfig()
	m, err := NewManager(cfg)
	require.NoError(t, err)
	require.NoError(t, m.RegisterProvider(cfg.Provider, fp))

	assert.NoError(t, m.Close())
}

func TestManager_Close_NilInner(t *testing.T) {
	m := &Manager{}
	assert.NoError(t, m.Close())
}

// =============================================================================
// mapQRDBError
// =============================================================================

func TestMapQRDBError(t *testing.T) {
	tests := []struct {
		name string
		in   error
		want error
	}{
		{"nil", nil, nil},
		{"provider not found", &qrdbsdk.EmbeddingProviderNotFoundError{Name: "x"}, ErrProviderNotFound},
		{"provider required", qrdbsdk.ErrEmbeddingProviderRequired, ErrProviderRequired},
		{"api url required", qrdbsdk.ErrEmbeddingAPIURLRequired, ErrAPIURLRequired},
		{"api key required", qrdbsdk.ErrEmbeddingAPIKeyRequired, ErrAPIKeyRequired},
		{"model required", qrdbsdk.ErrEmbeddingModelRequired, ErrModelRequired},
		{"passthrough", &fakeProviderError{msg: "other"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := mapQRDBError(tc.in)
			if tc.name == "passthrough" {
				// Unmapped errors pass through unchanged.
				assert.Equal(t, tc.in, got)
				return
			}
			if tc.want == nil {
				assert.NoError(t, got)
				return
			}
			assert.ErrorIs(t, got, tc.want)
		})
	}
}

// =============================================================================
// EmbedWithCacheStatus
// =============================================================================

func TestManager_EmbedWithCacheStatus(t *testing.T) {
	newManager := func(t *testing.T, cached bool) (*Manager, *fakeProvider) {
		t.Helper()
		cfg := validManagerConfig()
		cfg.CacheEnabled = cached
		cfg.CacheSize = 16
		cfg.CacheTTL = 3600
		m, err := NewManager(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = m.Close() })
		fp := &fakeProvider{dims: 3}
		require.NoError(t, m.RegisterProvider(cfg.Provider, fp))
		return m, fp
	}
	embed := func(t *testing.T, m *Manager, text string) ([]float32, bool) {
		t.Helper()
		vec, hit, err := m.EmbedWithCacheStatus(context.Background(), text)
		require.NoError(t, err)
		return vec, hit
	}

	t.Run("a repeated text is a hit", func(t *testing.T) {
		m, fp := newManager(t, true)
		first, hit := embed(t, m, "text")
		assert.False(t, hit)
		second, hit := embed(t, m, "text")
		assert.True(t, hit)
		assert.Equal(t, first, second)
		assert.Equal(t, 1, fp.embedCalls)
	})

	t.Run("without a cache every call is a miss", func(t *testing.T) {
		m, fp := newManager(t, false)
		_, hit := embed(t, m, "text")
		assert.False(t, hit)
		_, hit = embed(t, m, "text")
		assert.False(t, hit)
		assert.Equal(t, 2, fp.embedCalls)
	})

	t.Run("a failed call is no hit", func(t *testing.T) {
		m, fp := newManager(t, true)
		fp.embedErr = &fakeProviderError{msg: "provider failure"}
		vec, hit, err := m.EmbedWithCacheStatus(context.Background(), "text")
		assert.ErrorIs(t, err, fp.embedErr)
		assert.Nil(t, vec)
		assert.False(t, hit)
	})

	t.Run("a provider that cannot mark its calls gives no hit", func(t *testing.T) {
		cfg := validManagerConfig()
		m, err := NewManager(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = m.Close() })
		require.NoError(t, m.inner.RegisterProvider(cfg.Provider, &nativeQRDBProvider{dims: 2}))
		_, hit := embed(t, m, "text")
		assert.False(t, hit)
	})

	t.Run("a manager without an engine", func(t *testing.T) {
		_, hit, err := (&Manager{}).EmbedWithCacheStatus(context.Background(), "text")
		assert.ErrorIs(t, err, ErrProviderNotFound)
		assert.False(t, hit)
	})
}

// textRecorder is a Provider whose vector depends on the whole text, and which
// records each text it is sent.
type textRecorder struct {
	mu    sync.Mutex
	texts []string
}

func (r *textRecorder) Embed(_ context.Context, text string) ([]float32, error) {
	r.mu.Lock()
	r.texts = append(r.texts, text)
	r.mu.Unlock()
	return textVector(text), nil
}

func (r *textRecorder) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, text := range texts {
		vec, err := r.Embed(ctx, text)
		if err != nil {
			return nil, err
		}
		out[i] = vec
	}
	return out, nil
}

func (r *textRecorder) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.texts...)
}

func (r *textRecorder) Dimensions() int { return 2 }
func (r *textRecorder) MaxTokens() int  { return 100 }
func (r *textRecorder) Name() string    { return "recorder" }
func (r *textRecorder) Close() error    { return nil }

// textVector is the vector textRecorder gives a text: two texts get the same
// vector only when they are the same.
func textVector(text string) []float32 {
	var sum float32
	for i, b := range []byte(text) {
		sum += float32((i + 1) * int(b))
	}
	return []float32{float32(len(text)), sum}
}

func newCachedRecorderManager(t *testing.T) (*Manager, *textRecorder) {
	t.Helper()
	cfg := validManagerConfig()
	cfg.CacheEnabled = true
	cfg.CacheSize = 16
	cfg.CacheTTL = 3600
	m, err := NewManager(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	rec := &textRecorder{}
	require.NoError(t, m.RegisterProvider(cfg.Provider, rec))
	return m, rec
}

// TestManager_CacheIsPerTenant: the cache entries of one tenant never answer
// another tenant, and the provider always receives the caller's own text.
func TestManager_CacheIsPerTenant(t *testing.T) {
	acme := WithCacheTenant(context.Background(), "acme")
	globex := WithCacheTenant(context.Background(), "globex")
	system := context.Background()

	t.Run("two tenants send the same text", func(t *testing.T) {
		m, rec := newCachedRecorderManager(t)

		vec, hit, err := m.EmbedWithCacheStatus(acme, "hello")
		require.NoError(t, err)
		assert.False(t, hit, "the first call of a tenant is a miss")
		assert.Equal(t, textVector("hello"), vec)

		vec, hit, err = m.EmbedWithCacheStatus(globex, "hello")
		require.NoError(t, err)
		assert.False(t, hit, "another tenant's entry does not answer")
		assert.Equal(t, textVector("hello"), vec)

		vec, hit, err = m.EmbedWithCacheStatus(acme, "hello")
		require.NoError(t, err)
		assert.True(t, hit, "the same tenant's second call is a hit")
		assert.Equal(t, textVector("hello"), vec)

		assert.Equal(t, []string{"hello", "hello"}, rec.seen())
	})

	t.Run("Embed keeps the tenants apart", func(t *testing.T) {
		m, rec := newCachedRecorderManager(t)
		_, err := m.Embed(acme, "hello")
		require.NoError(t, err)
		_, err = m.Embed(globex, "hello")
		require.NoError(t, err)
		_, err = m.Embed(acme, "hello")
		require.NoError(t, err)
		assert.Equal(t, []string{"hello", "hello"}, rec.seen())
	})

	t.Run("a system text shaped like a tenant key gets its own vector", func(t *testing.T) {
		for _, shaped := range []string{"4:acme:hello", "emb-tenant/acme/hello", "acme:hello", "acme/hello"} {
			t.Run(shaped, func(t *testing.T) {
				m, rec := newCachedRecorderManager(t)
				_, err := m.Embed(acme, "hello")
				require.NoError(t, err)

				vec, hit, err := m.EmbedWithCacheStatus(system, shaped)
				require.NoError(t, err)
				assert.False(t, hit)
				assert.Equal(t, textVector(shaped), vec)
				assert.Equal(t, []string{"hello", shaped}, rec.seen())
			})
		}
	})

	t.Run("a tenant text shaped like a system key gets its own vector", func(t *testing.T) {
		m, rec := newCachedRecorderManager(t)
		_, err := m.Embed(system, "hello")
		require.NoError(t, err)

		vec, hit, err := m.EmbedWithCacheStatus(acme, "0::hello")
		require.NoError(t, err)
		assert.False(t, hit)
		assert.Equal(t, textVector("0::hello"), vec)
		assert.Equal(t, []string{"hello", "0::hello"}, rec.seen())
	})
}

// TestManager_NativeProviderSkipsTheCache: a provider that was not registered
// through RegisterProvider is sent the caller's text, never a cache key, and so
// is never answered from the cache.
func TestManager_NativeProviderSkipsTheCache(t *testing.T) {
	cfg := validManagerConfig()
	cfg.CacheEnabled = true
	cfg.CacheSize = 16
	cfg.CacheTTL = 3600
	m, err := NewManager(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	native := &textSeeingNative{}
	require.NoError(t, m.inner.RegisterProvider(cfg.Provider, native))

	ctx := WithCacheTenant(context.Background(), "acme")
	for range 2 {
		vec, hit, err := m.EmbedWithCacheStatus(ctx, "hello")
		require.NoError(t, err)
		assert.False(t, hit)
		assert.Equal(t, textVector("hello"), vec)
	}
	assert.Equal(t, []string{"hello", "hello"}, native.texts)
}

// TestManager_EmbedBatch_NativeProviderSkipsTheCache: the batch path of a
// native provider does not use the cache either, so it never answers one tenant
// with another's entry.
func TestManager_EmbedBatch_NativeProviderSkipsTheCache(t *testing.T) {
	cfg := validManagerConfig()
	cfg.CacheEnabled = true
	cfg.CacheSize = 16
	cfg.CacheTTL = 3600
	m, err := NewManager(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	native := &textSeeingNative{}
	require.NoError(t, m.inner.RegisterProvider(cfg.Provider, native))

	for _, tenant := range []string{"acme", "globex"} {
		vecs, err := m.EmbedBatch(WithCacheTenant(context.Background(), tenant), []string{"a", "bb"})
		require.NoError(t, err)
		assert.Equal(t, [][]float32{textVector("a"), textVector("bb")}, vecs)
	}
	assert.Equal(t, []string{"a", "bb", "a", "bb"}, native.texts)
}

// textSeeingNative is a native go-qrdb provider that records the texts it is
// sent.
type textSeeingNative struct {
	nativeQRDBProvider
	texts []string
}

func (n *textSeeingNative) Embed(_ context.Context, texts []string, _ string) (*qrdbsdk.EmbeddingResult, error) {
	out := make([][]float32, len(texts))
	for i, text := range texts {
		n.texts = append(n.texts, text)
		out[i] = textVector(text)
	}
	return &qrdbsdk.EmbeddingResult{Embeddings: out, Model: "native"}, nil
}

// TestManager_EmbedBatch_NativeProvider_Error covers the error branch of the
// native go-qrdb provider path in Manager.EmbedBatch.
func TestManager_EmbedBatch_NativeProvider_Error(t *testing.T) {
	cfg := validManagerConfig()
	m, err := NewManager(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })

	wantErr := errors.New("native batch failure")
	require.NoError(t, m.inner.RegisterProvider(cfg.Provider, &nativeQRDBProvider{embedErr: wantErr}))

	_, err = m.EmbedBatch(context.Background(), []string{"a", "b"})
	assert.ErrorIs(t, err, wantErr)
}
