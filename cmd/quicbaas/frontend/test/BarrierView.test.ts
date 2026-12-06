/**
 * BarrierView.test.ts
 *
 * Verifies that BarrierView renders the correct strategy-aware UI AND that
 * every HTTP call lands on the canonical /api/v1/barrier/* surface. The view
 * must NEVER hit /api/v1/seal/* — that path is gone.
 *
 * The view talks to the daemon via the typed @quicbaas/sdk RestBarrierClient
 * (constructed by createBarrierClient). We mock global fetch and assert each
 * call URL matches the expected canonical /api/v1/barrier/* path.
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/svelte';

// ----------------------------------------------------------------------------
// Helpers
// ----------------------------------------------------------------------------

interface RawBarrierStatus {
  sealed: boolean;
  initialized?: boolean;
  strategy: string;
  threshold?: number;
  total_shares?: number;
  shares_provided?: number;
  version?: number;
  hardware_backed?: boolean;
  initialized_at?: string;
}

function makeStatus(over: Partial<RawBarrierStatus> = {}): RawBarrierStatus {
  return {
    sealed: true,
    initialized: true,
    strategy: 'shamir',
    threshold: 2,
    total_shares: 3,
    shares_provided: 0,
    version: 1,
    initialized_at: '2025-01-01T00:00:00Z',
    ...over,
  };
}

// FetchSpy records every URL the view hits so tests can assert canonical
// /api/v1/barrier/* paths and prove no /api/v1/seal/* leaks.
interface FetchCall {
  url: string;
  method: string;
  body: unknown;
}

interface FetchSpy {
  calls: FetchCall[];
  mock: ReturnType<typeof vi.fn>;
}

function makeFetchSpy(
  responses: Record<string, (call: FetchCall) => unknown>,
): FetchSpy {
  const calls: FetchCall[] = [];
  const mock = vi.fn().mockImplementation((url: string, init?: RequestInit) => {
    const method = (init?.method ?? 'GET').toUpperCase();
    let body: unknown = undefined;
    if (init?.body !== undefined) {
      try { body = JSON.parse(init.body as string); }
      catch { body = init.body; }
    }
    const call: FetchCall = { url, method, body };
    calls.push(call);

    // FORBID legacy paths up-front — fail loudly if any code regresses.
    if (url.includes('/api/v1/seal/')) {
      throw new Error(`forbidden legacy URL hit: ${url}`);
    }
    if (url.includes('/api/v1/ceremony/')) {
      throw new Error(`forbidden legacy URL hit: ${url}`);
    }

    // Match the response handler by URL substring. Order: longest-first.
    const keys = Object.keys(responses).sort((a, b) => b.length - a.length);
    for (const key of keys) {
      if (url.includes(key)) {
        const data = responses[key](call);
        return Promise.resolve({
          ok: true,
          status: 200,
          statusText: 'OK',
          text: () => Promise.resolve(JSON.stringify(data ?? {})),
          json: () => Promise.resolve(data ?? {}),
        });
      }
    }

    // Default: empty 200.
    return Promise.resolve({
      ok: true,
      status: 200,
      statusText: 'OK',
      text: () => Promise.resolve('{}'),
      json: () => Promise.resolve({}),
    });
  });

  return { calls, mock };
}

// ----------------------------------------------------------------------------

// The quorum verbs are mocked on the SDK BarrierClient itself: status, init
// and the software unseal still go through the real RestBarrierClient (and
// so through the fetch spy), while quorumBegin and quorumSubmit are spies.
const quorumBegin = vi.fn();
const quorumSubmit = vi.fn();

vi.mock('@quicbaas/sdk', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@quicbaas/sdk')>();
  return {
    ...actual,
    createBarrierClient: async (...args: Parameters<typeof actual.createBarrierClient>) => {
      const client = await actual.createBarrierClient(...args);
      return Object.assign(client, { quorumBegin, quorumSubmit });
    },
  };
});

vi.mock('../src/stores/toast.svelte.ts', () => ({
  showToast: vi.fn(),
}));

import { APIError } from '@quicbaas/sdk';
import { showToast } from '../src/stores/toast.svelte.ts';
import BarrierView from '../src/views/security/BarrierView.svelte';

const quorumChallenge = {
  challenge_id: 'ch-9',
  domain: 'unseal',
  op: 'unseal',
  username: 'alice',
  factor: 'webauthn',
  nonce: 'bm9uY2U=',
};

// Routes go-qrdb v0.58.7 removed; the view must never reach them.
const removedRoutes = [
  '/barrier/shamir/unseal-share',
  '/barrier/shamir/unseal-shares',
  '/barrier/recovery/recover',
  '/barrier/root-token',
];

describe('BarrierView strategy-aware rendering', () => {
  let spy: FetchSpy;

  beforeEach(() => {
    vi.clearAllMocks();
    spy = makeFetchSpy({
      '/api/v1/barrier/status': () => makeStatus(),
    });
    vi.stubGlobal('fetch', spy.mock);
  });

  it('renders the "Barrier" page heading', async () => {
    render(BarrierView);
    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Barrier' })).toBeInTheDocument();
    });
  });

  it('hits /api/v1/barrier/status (never /api/v1/seal/status)', async () => {
    render(BarrierView);
    await waitFor(() => {
      expect(spy.calls.some((c) => c.url.endsWith('/api/v1/barrier/status'))).toBe(true);
    });
    // Regression guard.
    expect(spy.calls.every((c) => !c.url.includes('/api/v1/seal/'))).toBe(true);
  });

  it('disabled strategy shows the disabled banner', async () => {
    spy = makeFetchSpy({
      '/api/v1/barrier/status': () => makeStatus({ strategy: 'disabled', initialized: false }),
    });
    vi.stubGlobal('fetch', spy.mock);

    render(BarrierView);
    await waitFor(() => {
      expect(screen.getByTestId('barrier-strategy-disabled')).toBeInTheDocument();
    });
    expect(screen.getByTestId('barrier-status-badge')).toHaveTextContent('disabled');
  });

  it('software strategy shows a single password field when sealed', async () => {
    spy = makeFetchSpy({
      '/api/v1/barrier/status': () => makeStatus({ strategy: 'software', sealed: true }),
    });
    vi.stubGlobal('fetch', spy.mock);

    render(BarrierView);
    await waitFor(() => {
      expect(screen.getByTestId('barrier-strategy-software')).toBeInTheDocument();
    });
    expect(screen.getByLabelText(/Unseal password/i)).toBeInTheDocument();
    expect(screen.getByTestId('barrier-status-badge')).toHaveTextContent('software');
  });

  it('shamir strategy (uninitialized) shows the init form with threshold/total fields', async () => {
    spy = makeFetchSpy({
      '/api/v1/barrier/status': () => ({
        sealed: true,
        strategy: 'shamir',
        // Omit initialized_at to flag the daemon as uninitialized.
      }),
    });
    vi.stubGlobal('fetch', spy.mock);

    render(BarrierView);
    await waitFor(() => {
      expect(screen.getByTestId('barrier-strategy-shamir-init')).toBeInTheDocument();
    });
    expect(screen.getByLabelText(/Threshold/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/Total shares/i)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Initialize Shamir barrier/i })).toBeInTheDocument();
    expect(screen.getByTestId('barrier-status-badge')).toHaveTextContent('shamir');
  });

  it('shamir init posts to /api/v1/barrier/shamir/initialize', async () => {
    spy = makeFetchSpy({
      '/api/v1/barrier/shamir/initialize': () => ({
        shares: ['s1', 's2', 's3'],
        threshold: 2,
        total_shares: 3,
      }),
      '/api/v1/barrier/status': () => ({
        sealed: true,
        strategy: 'shamir',
      }),
    });
    vi.stubGlobal('fetch', spy.mock);

    render(BarrierView);
    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Initialize Shamir barrier/i })).toBeInTheDocument();
    });
    await fireEvent.click(screen.getByRole('button', { name: /Initialize Shamir barrier/i }));

    await waitFor(() => {
      const hits = spy.calls.filter((c) => c.url.endsWith('/api/v1/barrier/shamir/initialize'));
      expect(hits.length).toBeGreaterThan(0);
      expect(hits[0].method).toBe('POST');
    });
    expect(spy.calls.every((c) => !c.url.includes('/api/v1/seal/'))).toBe(true);
  });

  it('software unseal posts to /api/v1/barrier/unseal', async () => {
    spy = makeFetchSpy({
      '/api/v1/barrier/status': () => makeStatus({ strategy: 'software', sealed: true }),
      '/api/v1/barrier/unseal': () => ({}),
    });
    vi.stubGlobal('fetch', spy.mock);

    render(BarrierView);
    await waitFor(() => {
      expect(screen.getByLabelText(/Unseal password/i)).toBeInTheDocument();
    });
    await fireEvent.input(screen.getByLabelText(/Unseal password/i), {
      target: { value: 'secret-pw' },
    });
    await fireEvent.click(screen.getByRole('button', { name: /Unseal/i }));

    // The structural BarrierUnsealForm submits via client.unseal, which the
    // BarrierView adapter routes to the SDK's unseal -> POST
    // /api/v1/barrier/unseal for the software strategy. The anonymous share
    // route left with go-qrdb v0.58.7 and must not be hit.
    await waitFor(() => {
      const hits = spy.calls.filter((c) => c.url.endsWith('/api/v1/barrier/unseal'));
      expect(hits.length).toBeGreaterThan(0);
      expect(hits[0].method).toBe('POST');
    });
    for (const route of removedRoutes) {
      expect(spy.calls.filter((c) => c.url.includes(route))).toEqual([]);
    }
    expect(spy.calls.every((c) => !c.url.includes('/api/v1/seal/'))).toBe(true);
    expect(quorumSubmit).not.toHaveBeenCalled();
  });

  describe('shamir quorum unseal', () => {
    beforeEach(() => {
      quorumBegin.mockResolvedValue(quorumChallenge);
      quorumSubmit.mockResolvedValue({ domain: 'unseal', op: 'unseal', required: 2, submitted: 1, complete: false });
      spy = makeFetchSpy({
        '/api/v1/barrier/status': () => makeStatus({ strategy: 'shamir', sealed: true, threshold: 2 }),
      });
      vi.stubGlobal('fetch', spy.mock);
    });

    async function begin(username: string, factor = ''): Promise<void> {
      const form = await screen.findByTestId('barrier-quorum-begin');
      await fireEvent.input(screen.getByLabelText('Holder username'), { target: { value: username } });
      if (factor) {
        await fireEvent.input(screen.getByLabelText('Factor'), { target: { value: factor } });
      }
      await fireEvent.submit(form);
    }

    async function submitShare(share: string): Promise<void> {
      await fireEvent.input(screen.getByLabelText(/Recovery Key Share/i), { target: { value: share } });
      await fireEvent.click(screen.getByRole('button', { name: /^Submit$/ }));
    }

    it('begin calls the SDK quorumBegin in the unseal domain and shows the challenge', async () => {
      render(BarrierView);
      await begin(' alice ', 'webauthn');

      await waitFor(() => expect(quorumBegin).toHaveBeenCalledTimes(1));
      expect(quorumBegin).toHaveBeenCalledWith({ domain: 'unseal', op: 'unseal', username: 'alice', factor: 'webauthn' });
      const shown = await screen.findByTestId('barrier-quorum-challenge');
      expect(shown).toHaveTextContent('ch-9');
      expect(shown).toHaveTextContent('bm9uY2U=');
      expect(screen.getByLabelText('Factor response')).toBeInTheDocument();
    });

    it('begin refuses an empty username without calling the SDK', async () => {
      render(BarrierView);
      await begin('  ');

      const form = await screen.findByTestId('barrier-quorum-begin');
      await waitFor(() => expect(form).toHaveTextContent('username is required'));
      expect(quorumBegin).not.toHaveBeenCalled();
    });

    it('begin shows the server refusal and no challenge', async () => {
      quorumBegin.mockRejectedValueOnce(new APIError(403, 'holder not enrolled'));
      render(BarrierView);
      await begin('mallory');

      const form = await screen.findByTestId('barrier-quorum-begin');
      await waitFor(() => expect(form).toHaveTextContent('403 holder not enrolled'));
      expect(screen.queryByTestId('barrier-quorum-challenge')).toBeNull();
    });

    it('a share without a begun challenge is refused and nothing is sent', async () => {
      render(BarrierView);
      await screen.findByTestId('shamir-share-input');
      await submitShare('c2hhcmU=');

      await waitFor(() => {
        expect(showToast).toHaveBeenCalledWith({
          message: 'begin the quorum challenge for this holder first',
          type: 'error',
        });
      });
      expect(quorumSubmit).not.toHaveBeenCalled();
      for (const route of removedRoutes) {
        expect(spy.calls.filter((c) => c.url.includes(route))).toEqual([]);
      }
    });

    it('a share after begin calls the SDK quorumSubmit with the challenge and response', async () => {
      render(BarrierView);
      await begin('alice');
      await screen.findByTestId('barrier-quorum-challenge');
      await fireEvent.input(screen.getByLabelText('Factor response'), { target: { value: ' cmVzcA== ' } });
      await submitShare('c2hhcmU=');

      await waitFor(() => expect(quorumSubmit).toHaveBeenCalledTimes(1));
      expect(quorumSubmit).toHaveBeenCalledWith({
        domain: 'unseal',
        op: 'unseal',
        username: 'alice',
        challenge_id: 'ch-9',
        factor: 'webauthn',
        response: 'cmVzcA==',
        share: 'c2hhcmU=',
      });
      // A challenge is one-use: the next holder begins a fresh one.
      await waitFor(() => expect(screen.queryByTestId('barrier-quorum-challenge')).toBeNull());
      for (const route of removedRoutes) {
        expect(spy.calls.filter((c) => c.url.includes(route))).toEqual([]);
      }
    });

    it('a refused submit surfaces the server error', async () => {
      quorumSubmit.mockRejectedValueOnce(new APIError(401, 'factor response rejected'));
      render(BarrierView);
      await begin('alice');
      await screen.findByTestId('barrier-quorum-challenge');
      await submitShare('c2hhcmU=');

      await waitFor(() => {
        expect(showToast).toHaveBeenCalledWith({ message: 'factor response rejected', type: 'error' });
      });
      expect(screen.getByTestId('shamir-share-input')).toHaveTextContent('factor response rejected');
    });
  });

  it('shamir strategy (initialized + sealed) shows share input + progress meter', async () => {
    spy = makeFetchSpy({
      '/api/v1/barrier/status': () => makeStatus({
        strategy: 'shamir',
        sealed: true,
        threshold: 3,
        total_shares: 5,
        shares_provided: 1,
      }),
    });
    vi.stubGlobal('fetch', spy.mock);

    render(BarrierView);
    await waitFor(() => {
      expect(screen.getByTestId('barrier-strategy-shamir-unseal')).toBeInTheDocument();
    });
    expect(screen.getByTestId('shamir-share-input')).toBeInTheDocument();
    expect(screen.getByTestId('shamir-progress-bar')).toBeInTheDocument();
    expect(screen.getByTestId('shamir-progress-text')).toHaveTextContent('1 / 3');
  });

  it('tpm2 strategy shows auto-init / auto-unseal banner and hardware_backed badge', async () => {
    spy = makeFetchSpy({
      '/api/v1/barrier/status': () => makeStatus({
        strategy: 'tpm2',
        hardware_backed: true,
        sealed: false,
      }),
    });
    vi.stubGlobal('fetch', spy.mock);

    render(BarrierView);
    await waitFor(() => {
      expect(screen.getByTestId('barrier-strategy-auto')).toBeInTheDocument();
    });
    expect(screen.getByText(/Auto-init at boot/i)).toBeInTheDocument();
    expect(screen.getByTestId('barrier-auto-unseal-active')).toBeInTheDocument();
    const badge = screen.getByTestId('barrier-status-badge');
    expect(badge).toHaveTextContent('tpm2');
    expect(badge).toHaveTextContent('hardware_backed');
  });

  it('pkcs11 strategy classifies as hardware_backed and uses auto banner', async () => {
    spy = makeFetchSpy({
      '/api/v1/barrier/status': () => makeStatus({
        strategy: 'pkcs11',
        hardware_backed: true,
        sealed: false,
      }),
    });
    vi.stubGlobal('fetch', spy.mock);

    render(BarrierView);
    await waitFor(() => {
      expect(screen.getByTestId('barrier-strategy-auto')).toBeInTheDocument();
    });
    expect(screen.getByTestId('barrier-status-badge')).toHaveTextContent('pkcs11');
  });

  it('aws-kms strategy shows the auto banner with the strategy in the badge', async () => {
    spy = makeFetchSpy({
      '/api/v1/barrier/status': () => makeStatus({
        strategy: 'aws-kms',
        hardware_backed: true,
        sealed: false,
      }),
    });
    vi.stubGlobal('fetch', spy.mock);

    render(BarrierView);
    await waitFor(() => {
      expect(screen.getByTestId('barrier-strategy-auto')).toBeInTheDocument();
    });
    expect(screen.getByTestId('barrier-status-badge')).toHaveTextContent('aws-kms');
  });

  it('regression: never calls /api/v1/seal/* across any strategy', async () => {
    const strategies = ['software', 'shamir', 'tpm2', 'pkcs11', 'aws-kms', 'disabled'];
    for (const strategy of strategies) {
      const localSpy = makeFetchSpy({
        '/api/v1/barrier/status': () => makeStatus({ strategy }),
      });
      vi.stubGlobal('fetch', localSpy.mock);
      const { unmount } = render(BarrierView);
      await waitFor(() => {
        expect(localSpy.calls.length).toBeGreaterThan(0);
      });
      expect(localSpy.calls.every((c) => !c.url.includes('/api/v1/seal/'))).toBe(true);
      expect(localSpy.calls.every((c) => !c.url.includes('/api/v1/ceremony/'))).toBe(true);
      unmount();
    }
  });
});
