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

/**
 * Proves, through the real SDK REST client with an intercepted fetch, that
 * requests made through getSDKClient go to the page's own daemon, even when
 * an earlier build left a daemon address in browser storage, and that the
 * session calls use that same client.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@quicbaas/sdk', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@quicbaas/sdk')>();
  return {
    ...actual,
    createClient: vi.fn(actual.createClient),
    // Force the browser/REST path regardless of the jsdom runtime.
    isWailsRuntime: () => false,
  };
});
vi.mock('../../src/stores/toast.svelte.ts', () => ({ showToast: vi.fn() }));

import { getOriginSDKClient, getSDKClient, resetSDKClient } from '../../src/stores/sdkClient.ts';
import { setAuthenticated, setUnauthenticated } from '../../src/stores/auth.svelte.ts';

const ORIGIN = window.location.origin;
const OTHER = 'https://other.example:8443';
const JOBS = '/api/v1/orchestrator/jobs';

let fetchMock: ReturnType<typeof vi.fn>;

function urls(): string[] {
  return fetchMock.mock.calls.map((c) => String(c[0]));
}

function lastURL(): string {
  const all = urls();
  return all[all.length - 1] ?? '';
}

function lastAuthorization(): string | undefined {
  const call = fetchMock.mock.calls[fetchMock.mock.calls.length - 1];
  const init = (call?.[1] ?? {}) as RequestInit;
  return (init.headers as Record<string, string> | undefined)?.['Authorization'];
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  });
}

beforeEach(() => {
  window.localStorage.clear();
  resetSDKClient();
  setUnauthenticated();
  vi.clearAllMocks();
  fetchMock = vi.fn(async (url: string) => {
    if (String(url).endsWith('/api/v1/iam/validate')) return json({ valid: true });
    return json({ jobs: [] });
  });
  vi.stubGlobal('fetch', fetchMock);
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  resetSDKClient();
  setUnauthenticated();
  window.localStorage.clear();
});

describe('SDK client stays on the page origin', () => {
  it('an address left in browser storage by an earlier build is ignored', async () => {
    window.localStorage.setItem(
      'quicbaas.connection.v1',
      JSON.stringify({ transport: 'rest', baseURL: OTHER }),
    );
    setAuthenticated({ access_token: 'tok-1' });
    await (await getSDKClient()).orchestrator.listJobs('system');
    expect(lastURL().startsWith(`${ORIGIN}${JOBS}`)).toBe(true);
    expect(lastAuthorization()).toBe('Bearer tok-1');
    expect(urls().some((u) => u.startsWith(OTHER))).toBe(false);
  });

  it('session calls use the same page-origin client', async () => {
    expect(await getOriginSDKClient()).toBe(await getSDKClient());
  });
});
