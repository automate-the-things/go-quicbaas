/**
 * EmbeddingsView.test.ts
 *
 * Verifies that EmbeddingsView renders correctly and the primary actions call
 * the SDK with the correct shape:
 *  - Provider table is populated from client.embeddings.listProviders on mount
 *  - "Generate" button invokes client.embeddings.generate with the right payload
 *  - Results (dimensions, vector preview) surface after a successful generation
 *  - Error states are shown when the SDK rejects
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/svelte';

// ---------------------------------------------------------------------------
// Mock SDK client
// ---------------------------------------------------------------------------

const {
  mockGenerate,
  mockListProviders,
  mockGetCacheStats,
  mockClearCache,
  mockGetProvider,
  mockSetDefaultProvider,
  mockSetProviderStatus,
} = vi.hoisted(() => ({
  mockGenerate: vi.fn(),
  mockListProviders: vi.fn(),
  mockGetCacheStats: vi.fn(),
  mockClearCache: vi.fn(),
  mockGetProvider: vi.fn(),
  mockSetDefaultProvider: vi.fn(),
  mockSetProviderStatus: vi.fn(),
}));

vi.mock('../src/stores/sdkClient.ts', () => ({
  getSDKClient: vi.fn().mockResolvedValue({
    embeddings: {
      generate: mockGenerate,
      listProviders: mockListProviders,
      getCacheStats: mockGetCacheStats,
      clearCache: mockClearCache,
      getProvider: mockGetProvider,
      setDefaultProvider: mockSetDefaultProvider,
      setProviderStatus: mockSetProviderStatus,
    },
  }),
}));

vi.mock('../src/stores/toast.svelte.ts', () => ({
  showToast: vi.fn(),
}));

vi.mock('../src/stores/router.svelte.ts', () => ({
  navigateTo: vi.fn(),
  routerStore: { route: { name: 'embeddings', params: {}, hash: '#/embeddings' } },
}));

import EmbeddingsView from '../src/views/ai/EmbeddingsView.svelte';
import { getSDKClient } from '../src/stores/sdkClient.ts';

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe('EmbeddingsView', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockListProviders.mockResolvedValue({
      providers: [
        { name: 'openai-ada', type: 'openai', model: 'text-embedding-ada-002', dimensions: 1536, status: 'available' },
        { name: 'local-minilm', type: 'local', model: 'all-MiniLM-L6-v2', dimensions: 384, status: 'available' },
      ],
      default_provider: 'openai-ada',
    });
    mockGenerate.mockResolvedValue({
      embedding: [0.123456, -0.234567, 0.345678, -0.456789, 0.567890, -0.678901, 0.789012, -0.890123, 0.901234],
      metadata: {
        provider: 'openai-ada',
        model: 'text-embedding-ada-002',
        cache_hit: false,
      },
    });
    mockGetCacheStats.mockResolvedValue({
      enabled: true,
      size: 12450,
      capacity: 50000,
      hits: 8730,
      misses: 1270,
      hit_rate: 0.873,
      evictions: 12,
      memory_bytes: 5 * 1024 * 1024,
      compression_enabled: false,
      timestamp: '2026-12-03T00:00:00Z',
    });
    mockClearCache.mockResolvedValue({ entries_cleared: 12450, timestamp: '2026-12-03T00:00:00Z' });
    mockSetDefaultProvider.mockResolvedValue(undefined);
    mockSetProviderStatus.mockResolvedValue({ name: 'local-minilm', enabled: false, timestamp: 't' });
    vi.mocked(getSDKClient).mockResolvedValue({
      embeddings: {
        generate: mockGenerate,
        listProviders: mockListProviders,
        getCacheStats: mockGetCacheStats,
        clearCache: mockClearCache,
        getProvider: mockGetProvider,
        setDefaultProvider: mockSetDefaultProvider,
        setProviderStatus: mockSetProviderStatus,
      },
    } as never);
  });

  it('calls listProviders on mount', async () => {
    render(EmbeddingsView);
    await waitFor(() => {
      expect(mockListProviders).toHaveBeenCalledWith(
        expect.objectContaining({ include_unavailable: false }),
      );
    });
  });

  it('renders provider names from listProviders response', async () => {
    render(EmbeddingsView);
    await waitFor(() => {
      // Provider names appear in both table and select — assert at least one instance exists
      expect(screen.getAllByText('openai-ada').length).toBeGreaterThan(0);
      expect(screen.getAllByText('local-minilm').length).toBeGreaterThan(0);
    });
  });

  it('renders the "Generate" button', async () => {
    render(EmbeddingsView);
    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Generate Embedding/i })).toBeInTheDocument();
    });
  });

  it('calls client.embeddings.generate with correct shape when Generate is clicked', async () => {
    render(EmbeddingsView);
    await waitFor(() => screen.getByRole('button', { name: /Generate Embedding/i }));

    // Fill in the input text textarea
    const ta = screen.getByPlaceholderText(/Enter text to embed/i);
    expect(ta).toBeDefined();
    await fireEvent.input(ta, { target: { value: 'Hello, embedding world!' } });

    await fireEvent.click(screen.getByRole('button', { name: /Generate Embedding/i }));

    await waitFor(() => {
      expect(mockGenerate).toHaveBeenCalledWith(
        expect.objectContaining({
          text: 'Hello, embedding world!',
        }),
      );
    });
  });

  it('displays dimensions and vector preview after successful generation', async () => {
    render(EmbeddingsView);
    await waitFor(() => screen.getByRole('button', { name: /Generate Embedding/i }));

    const ta = screen.getByPlaceholderText(/Enter text to embed/i);
    await fireEvent.input(ta, { target: { value: 'test input' } });
    await fireEvent.click(screen.getByRole('button', { name: /Generate Embedding/i }));

    await waitFor(() => {
      // Dimensions label appears in both table header and result panel — at least one must exist
      expect(screen.getAllByText(/Dimensions/i).length).toBeGreaterThan(0);
      // Vector preview section heading
      expect(screen.getByText(/Vector Preview/i)).toBeInTheDocument();
    });
  });

  it('shows the provider and model from the flat body the server returns', async () => {
    mockGenerate.mockResolvedValueOnce({
      embedding: [0.1, 0.2, 0.3],
      model: 'text-embedding-3-small',
      provider: 'openai',
      dimensions: 3,
      cache_hit: true,
      timestamp: '2026-01-01T00:00:00Z',
    });
    render(EmbeddingsView);
    await waitFor(() => screen.getByRole('button', { name: /Generate Embedding/i }));

    const ta = screen.getByPlaceholderText(/Enter text to embed/i);
    await fireEvent.input(ta, { target: { value: 'test input' } });
    await fireEvent.click(screen.getByRole('button', { name: /Generate Embedding/i }));

    expect(await screen.findByText('text-embedding-3-small')).toBeInTheDocument();
    expect(screen.getAllByText('openai').length).toBeGreaterThan(0);
  });

  it('shows error message when generate fails', async () => {
    mockGenerate.mockRejectedValueOnce(new Error('model not loaded'));
    render(EmbeddingsView);
    await waitFor(() => screen.getByRole('button', { name: /Generate Embedding/i }));

    const ta = screen.getByPlaceholderText(/Enter text to embed/i);
    await fireEvent.input(ta, { target: { value: 'anything' } });
    await fireEvent.click(screen.getByRole('button', { name: /Generate Embedding/i }));

    await waitFor(() => {
      expect(screen.getByText(/model not loaded/i)).toBeInTheDocument();
    });
  });

  it('shows error when Generate is clicked with empty input', async () => {
    render(EmbeddingsView);
    await waitFor(() => screen.getByRole('button', { name: /Generate Embedding/i }));

    // Click Generate without entering any text
    await fireEvent.click(screen.getByRole('button', { name: /Generate Embedding/i }));

    await waitFor(() => {
      expect(screen.getByText(/Input text is required/i)).toBeInTheDocument();
    });
    expect(mockGenerate).not.toHaveBeenCalled();
  });

  it('shows error alert when listProviders fails', async () => {
    mockListProviders.mockRejectedValueOnce(new Error('provider registry unavailable'));
    render(EmbeddingsView);
    await waitFor(() => {
      expect(screen.getByText(/provider registry unavailable/i)).toBeInTheDocument();
    });
  });

  /**
   * Regression: the "default" provider badge previously rendered as
   * `badge-primary`, which paints with the brand red and reads as a
   * destructive/error tag. The badge MUST NOT use any destructive class
   * (badge-error, badge-primary on the brand-red theme, or any explicit
   * red background utility).
   */
  it('renders the "default" provider badge with a non-destructive style', async () => {
    render(EmbeddingsView);

    const badge = await screen.findByTestId('default-provider-badge');
    expect(badge).toBeInTheDocument();
    expect(badge.textContent?.trim()).toBe('default');

    const cls = badge.className;
    expect(cls).not.toMatch(/\bbadge-error\b/);
    expect(cls).not.toMatch(/\bbadge-primary\b/);
    expect(cls).not.toMatch(/\bbg-red-/);
    expect(cls).not.toMatch(/\bbg-error\b/);
    // The badge must still be visually marked — assert at least one
    // non-destructive style hook is present.
    expect(cls).toMatch(/\bbadge-success\b|\bbadge-outline\b|\bbadge-ghost\b|\bbadge-neutral\b/);
  });

  // -------------------------------------------------------------------------
  // Cache Statistics (#3016)
  // -------------------------------------------------------------------------

  it('calls getCacheStats on mount and renders the cache statistics', async () => {
    render(EmbeddingsView);
    await waitFor(() => {
      expect(mockGetCacheStats).toHaveBeenCalledTimes(1);
      expect(screen.getByText('87.3%')).toBeInTheDocument();
    });
    expect(screen.getByText(/12,450/)).toBeInTheDocument();
    expect(screen.getByText('8,730')).toBeInTheDocument();
    expect(screen.getByText('5.0 MB')).toBeInTheDocument();
  });

  it('shows "Cache not configured" on a 503 without an error toast', async () => {
    const { showToast } = await import('../src/stores/toast.svelte.ts');
    mockGetCacheStats.mockRejectedValue(
      Object.assign(new Error('embedding service not configured'), { status: 503 }),
    );
    render(EmbeddingsView);
    await waitFor(() => {
      expect(screen.getByText(/cache not configured/i)).toBeInTheDocument();
    });
    expect(showToast).not.toHaveBeenCalledWith(expect.objectContaining({ type: 'error' }));
  });

  it('Clear Cache asks for confirmation, then clears all and refetches the stats', async () => {
    render(EmbeddingsView);
    await waitFor(() => expect(screen.getByText('87.3%')).toBeInTheDocument());

    await fireEvent.click(screen.getByRole('button', { name: 'Clear Cache' }));
    expect(mockClearCache).not.toHaveBeenCalled();

    const dialog = screen.getByRole('dialog', { name: 'Clear cache confirmation' });
    expect(dialog).toHaveTextContent(/Cached embeddings are recalculated on next use/);
    await fireEvent.click(within(dialog).getByRole('button', { name: 'Clear' }));

    await waitFor(() => {
      expect(mockClearCache).toHaveBeenCalledTimes(1);
      expect(mockClearCache).toHaveBeenCalledWith({ all: true });
      expect(mockGetCacheStats).toHaveBeenCalledTimes(2);
    });
    expect(screen.queryByRole('dialog', { name: 'Clear cache confirmation' })).not.toBeInTheDocument();
  });

  // -------------------------------------------------------------------------
  // Provider details (#3016)
  // -------------------------------------------------------------------------

  function providerDetails(name: string, isDefault: boolean) {
    return {
      name,
      type: 'openai',
      model: 'text-embedding-ada-002',
      dimensions: 1536,
      max_tokens: 8191,
      max_batch_size: 100,
      status: 'available',
      api_url: `https://${name}.example.test/v1`,
      rate_limit_per_minute: 3000,
      is_default: isDefault,
      success_count: 42,
      error_count: 1,
      timeout: '30s',
      avg_latency: '123ms',
      timestamp: '2026-12-03T00:00:00Z',
    };
  }

  it('opens the provider details dialog from the provider name', async () => {
    mockGetProvider.mockResolvedValue(providerDetails('openai-ada', true));
    render(EmbeddingsView);

    await fireEvent.click(await screen.findByRole('button', { name: 'View details for openai-ada' }));
    expect(mockGetProvider).toHaveBeenCalledWith('openai-ada');

    const dialog = await screen.findByRole('dialog', { name: 'Provider details' });
    await waitFor(() => {
      expect(within(dialog).getByText('https://openai-ada.example.test/v1')).toBeInTheDocument();
      expect(within(dialog).getByText('123ms')).toBeInTheDocument();
    });
    // The default provider offers no Set as Default.
    expect(within(dialog).queryByRole('button', { name: /Set as Default/i })).not.toBeInTheDocument();

    await fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }));
    expect(screen.queryByRole('dialog', { name: 'Provider details' })).not.toBeInTheDocument();
  });

  it('Set as Default in the provider details calls setDefaultProvider and refetches the details', async () => {
    mockGetProvider.mockResolvedValue(providerDetails('local-minilm', false));
    render(EmbeddingsView);

    await fireEvent.click(await screen.findByRole('button', { name: 'View details for local-minilm' }));
    const dialog = await screen.findByRole('dialog', { name: 'Provider details' });
    const setDefault = await within(dialog).findByRole('button', { name: /Set as Default/i });
    await fireEvent.click(setDefault);

    await waitFor(() => {
      expect(mockSetDefaultProvider).toHaveBeenCalledWith('local-minilm');
      expect(mockGetProvider).toHaveBeenCalledTimes(2);
    });
  });
});
