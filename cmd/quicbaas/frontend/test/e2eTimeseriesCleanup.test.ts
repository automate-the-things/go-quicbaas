/**
 * Regression test for the time-series E2E cleanup (issue #2577).
 *
 * The daemon's DELETE /api/v1/timeseries/series reads the metric from a
 * JSON body and ignores the query string, so the cleanup must send
 * `{"metric": ...}` as the body; a refused delete (anything other than ok
 * or 404) must fail the cleanup instead of leaving the series behind.
 */
import { describe, it, expect } from 'vitest';
import { deleteSeries } from './e2e/fixtures/timeseries_cleanup.ts';

const URL = 'https://node.test/api/v1/timeseries/series';

interface Call {
  url: string;
  init?: RequestInit;
}

function stubFetch(status: number): { calls: Call[]; fn: (url: string, init?: RequestInit) => Promise<Response> } {
  const calls: Call[] = [];
  const fn = async (url: string, init?: RequestInit): Promise<Response> => {
    calls.push({ url, init });
    return new Response(status === 204 ? null : '{}', { status });
  };
  return { calls, fn };
}

describe('deleteSeries', () => {
  it('sends DELETE with the metric as a JSON body and no query string', async () => {
    const { calls, fn } = stubFetch(200);
    await deleteSeries(URL, 'm1', fn);
    expect(calls).toHaveLength(1);
    const { url, init } = calls[0];
    expect(url).toBe(URL);
    expect(url).not.toContain('?');
    expect(init?.method).toBe('DELETE');
    expect((init?.headers as Record<string, string>)['Content-Type']).toBe('application/json');
    expect(init?.body).toBe('{"metric":"m1"}');
  });

  it('rejects when the daemon refuses the delete (400)', async () => {
    const { fn } = stubFetch(400);
    await expect(deleteSeries(URL, 'm1', fn)).rejects.toThrow(/m1.*400/);
  });

  it('resolves when the series is already gone (404)', async () => {
    const { fn } = stubFetch(404);
    await expect(deleteSeries(URL, 'm1', fn)).resolves.toBeUndefined();
  });
});
