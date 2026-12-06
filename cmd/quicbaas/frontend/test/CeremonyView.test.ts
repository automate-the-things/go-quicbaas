/**
 * CeremonyView.test.ts
 *
 * Verifies that CeremonyView drives the go-qrdb v0.58.7 holder quorum
 * (begin, then submit) through the SDK BarrierClient's quorumBegin and
 * quorumSubmit, and that it never reaches a route v0.58.7 removed (the
 * officer list, claim-cert, claim-share, enroll-external-officer and the
 * legacy /api/v1/ceremony/* and /api/v1/seal/* surfaces).
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/svelte';

const quorumBegin = vi.fn();
const quorumSubmit = vi.fn();
const createBarrierClient = vi.fn();

vi.mock('@quicbaas/sdk', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@quicbaas/sdk')>();
  return {
    ...actual,
    isWailsRuntime: () => false,
    createBarrierClient: (...args: unknown[]) => createBarrierClient(...args),
  };
});

vi.mock('../src/stores/toast.svelte.ts', () => ({
  showToast: vi.fn(),
}));

import { APIError } from '@quicbaas/sdk';
import { showToast } from '../src/stores/toast.svelte.ts';
import CeremonyView from '../src/views/security/CeremonyView.svelte';

const challenge = {
  challenge_id: 'ch-1',
  domain: 'unseal',
  op: 'unseal',
  username: 'alice',
  factor: 'webauthn',
  nonce: 'bm9uY2U=',
  expires_at: '2026-12-06T00:05:00Z',
};

const removedRoutes = [
  '/init/officers',
  '/init/claim-cert',
  '/init/officer-share',
  '/init/enroll-external-officer',
  '/barrier/shamir/unseal-share',
  '/api/v1/ceremony/',
  '/api/v1/seal/',
];

async function beginAs(username: string, factor = ''): Promise<void> {
  const form = await screen.findByTestId('ceremony-quorum-begin');
  await fireEvent.input(within(form).getByLabelText(/^Username$/i), { target: { value: username } });
  if (factor) {
    await fireEvent.input(within(form).getByLabelText(/^Factor/i), { target: { value: factor } });
  }
  await fireEvent.submit(form);
}

describe('CeremonyView', () => {
  let fetchMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    vi.clearAllMocks();
    quorumBegin.mockResolvedValue(challenge);
    quorumSubmit.mockResolvedValue({ domain: 'unseal', op: 'unseal', required: 3, submitted: 1, complete: false });
    createBarrierClient.mockResolvedValue({ quorumBegin, quorumSubmit });
    // The quorum goes through the SDK client; any raw fetch is a regression.
    fetchMock = vi.fn().mockRejectedValue(new Error('unexpected fetch'));
    vi.stubGlobal('fetch', fetchMock);
  });

  it('renders the "Ceremony" heading and the quorum begin form', async () => {
    render(CeremonyView);
    expect(await screen.findByRole('heading', { name: 'Ceremony' })).toBeInTheDocument();
    const form = screen.getByTestId('ceremony-quorum-begin');
    expect(within(form).getByLabelText(/^Operation$/i)).toBeInTheDocument();
    expect(within(form).getByLabelText(/^Username$/i)).toBeInTheDocument();
    expect(within(form).getByLabelText(/^Factor/i)).toBeInTheDocument();
    expect(within(form).getByRole('button', { name: /Begin/i })).toBeInTheDocument();
  });

  it('offers every quorum op of both key domains', async () => {
    render(CeremonyView);
    const select = (await screen.findByLabelText(/^Operation$/i)) as HTMLSelectElement;
    const labels = Array.from(select.options).map((o) => o.textContent ?? '');
    expect(labels).toEqual([
      'Unseal (unseal key)',
      'Seal (unseal key)',
      'Root token (unseal key)',
      'Rekey (unseal key)',
      'Rekey (recovery key)',
      'Recover (recovery key)',
    ]);
  });

  it('no longer renders the removed officer list, claim or enroll surfaces', async () => {
    render(CeremonyView);
    await screen.findByTestId('ceremony-quorum-begin');
    for (const id of ['ceremony-officer-list', 'ceremony-claim-challenge', 'ceremony-claim-share', 'ceremony-enroll-form']) {
      expect(screen.queryByTestId(id)).toBeNull();
    }
    expect(screen.queryByRole('button', { name: /Enroll Officer/i })).toBeNull();
  });

  it('begin calls the SDK quorumBegin with the chosen op and shows the challenge', async () => {
    render(CeremonyView);
    await beginAs('  alice  ', 'webauthn');

    await waitFor(() => expect(quorumBegin).toHaveBeenCalledTimes(1));
    expect(quorumBegin).toHaveBeenCalledWith({ domain: 'unseal', op: 'unseal', username: 'alice', factor: 'webauthn' });
    const shown = await screen.findByTestId('ceremony-quorum-challenge');
    expect(shown).toHaveTextContent('ch-1');
    expect(shown).toHaveTextContent('webauthn');
    expect(shown).toHaveTextContent('bm9uY2U=');
    expect(screen.getByTestId('ceremony-quorum-submit')).toBeInTheDocument();
    expect(createBarrierClient).toHaveBeenCalledWith('rest', expect.objectContaining({ baseURL: expect.any(String) }));
  });

  it('begin sends the recovery domain for a recovery-key op and omits an empty factor', async () => {
    render(CeremonyView);
    const select = (await screen.findByLabelText(/^Operation$/i)) as HTMLSelectElement;
    await fireEvent.change(select, { target: { value: '5' } });
    await beginAs('bob');

    await waitFor(() => expect(quorumBegin).toHaveBeenCalledTimes(1));
    expect(quorumBegin).toHaveBeenCalledWith({ domain: 'recovery', op: 'recover', username: 'bob' });
  });

  it('begin refuses an empty username without calling the SDK', async () => {
    render(CeremonyView);
    await beginAs('   ');

    expect(await screen.findByRole('alert')).toHaveTextContent('username is required');
    expect(quorumBegin).not.toHaveBeenCalled();
  });

  it('begin shows the server refusal and no challenge', async () => {
    quorumBegin.mockRejectedValueOnce(new APIError(403, 'factor not enrolled'));
    render(CeremonyView);
    await beginAs('alice');

    expect(await screen.findByRole('alert')).toHaveTextContent('403 factor not enrolled');
    expect(screen.queryByTestId('ceremony-quorum-challenge')).toBeNull();
    expect(screen.queryByTestId('ceremony-quorum-submit')).toBeNull();
  });

  it('submit calls the SDK quorumSubmit with the challenge, response and share', async () => {
    render(CeremonyView);
    await beginAs('alice');
    const form = await screen.findByTestId('ceremony-quorum-submit');
    await fireEvent.input(within(form).getByLabelText(/Factor response/i), { target: { value: ' cmVzcA== ' } });
    await fireEvent.input(within(form).getByLabelText(/^Share/i), { target: { value: ' c2hhcmU= ' } });
    await fireEvent.submit(form);

    await waitFor(() => expect(quorumSubmit).toHaveBeenCalledTimes(1));
    expect(quorumSubmit).toHaveBeenCalledWith({
      domain: 'unseal',
      op: 'unseal',
      username: 'alice',
      challenge_id: 'ch-1',
      factor: 'webauthn',
      response: 'cmVzcA==',
      share: 'c2hhcmU=',
    });
    const outcome = await screen.findByTestId('ceremony-quorum-outcome');
    expect(outcome).toHaveTextContent('unseal: 1/3');
    expect(outcome).toHaveTextContent('waiting for more holders');
    expect(showToast).toHaveBeenCalledWith({ message: 'Share accepted (1/3)', type: 'success' });
    // A challenge is one-use: the submit form goes away until the next begin.
    expect(screen.queryByTestId('ceremony-quorum-submit')).toBeNull();
  });

  it('a completing root-token submit shows the one-time root token', async () => {
    quorumBegin.mockResolvedValueOnce({ ...challenge, op: 'root-token' });
    quorumSubmit.mockResolvedValueOnce({
      domain: 'unseal', op: 'root-token', required: 2, submitted: 2, complete: true, root_token: 'rt-123',
    });
    render(CeremonyView);
    await beginAs('alice');
    const form = await screen.findByTestId('ceremony-quorum-submit');
    await fireEvent.input(within(form).getByLabelText(/^Share/i), { target: { value: 'c2hhcmU=' } });
    await fireEvent.submit(form);

    expect(await screen.findByTestId('ceremony-quorum-root-token')).toHaveTextContent('rt-123');
    expect(screen.getByTestId('ceremony-quorum-outcome')).toHaveTextContent('(complete)');
    expect(showToast).toHaveBeenCalledWith({ message: 'Quorum root-token complete', type: 'success' });
  });

  it('submit refuses an empty share without calling the SDK', async () => {
    render(CeremonyView);
    await beginAs('alice');
    const form = await screen.findByTestId('ceremony-quorum-submit');
    await fireEvent.submit(form);

    expect(await screen.findByRole('alert')).toHaveTextContent('share is required');
    expect(quorumSubmit).not.toHaveBeenCalled();
  });

  it('submit shows the server refusal and keeps the challenge for a retry', async () => {
    quorumSubmit.mockRejectedValueOnce(new APIError(401, 'factor response rejected'));
    render(CeremonyView);
    await beginAs('alice');
    const form = await screen.findByTestId('ceremony-quorum-submit');
    await fireEvent.input(within(form).getByLabelText(/^Share/i), { target: { value: 'c2hhcmU=' } });
    await fireEvent.submit(form);

    expect(await screen.findByRole('alert')).toHaveTextContent('401 factor response rejected');
    expect(screen.getByTestId('ceremony-quorum-submit')).toBeInTheDocument();
    expect(screen.queryByTestId('ceremony-quorum-outcome')).toBeNull();
  });

  it('regression: never fetches a removed route on any operation', async () => {
    render(CeremonyView);
    await beginAs('alice');
    const form = await screen.findByTestId('ceremony-quorum-submit');
    await fireEvent.input(within(form).getByLabelText(/^Share/i), { target: { value: 'c2hhcmU=' } });
    await fireEvent.submit(form);
    await waitFor(() => expect(quorumSubmit).toHaveBeenCalledTimes(1));

    const urls = fetchMock.mock.calls.map((c) => String(c[0]));
    for (const route of removedRoutes) {
      expect(urls.filter((u) => u.includes(route))).toEqual([]);
    }
    expect(urls).toEqual([]);
  });
});
