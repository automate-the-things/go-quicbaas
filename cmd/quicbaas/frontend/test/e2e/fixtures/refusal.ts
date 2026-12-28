/**
 * fixtures/refusal.ts
 *
 * A refusal counts only when the daemon answered the request with an error.
 *
 * The views catch every exception from a submit (a daemon error, but also a
 * client-side failure before any request leaves) and show its message in the
 * same `.alert.alert-error`. An alert alone therefore proves nothing about the
 * daemon. Each refusal branch arms `page.waitForResponse(respondsTo(...))`
 * before the click, awaits it after (a request that was never sent fails
 * through the wait's timeout), and hands the response to
 * `expectDaemonRefusal`, which requires a non-2xx answer carrying one of the
 * endpoint's own (status, error message) pairs (the caller's `expected`
 * list, for example VECTOR_UNAVAILABLE: 503 "vector service not available"),
 * and that the alert shows that message. Any other answer (a 400 from a
 * client serialization bug, a 401, a 404, the right status with another
 * message) fails instead of counting as a refusal. The success path calls `expectDaemonSuccess`.
 */

import { expect, type Locator, type Response } from '@playwright/test';
import { checkRefusal, type ExpectedRefusal } from './refusal_status.ts';

export {
  type ExpectedRefusal,
  ACCOUNTS_UNAVAILABLE,
  MESSAGING_UNAVAILABLE,
  OBJECTS_UNAVAILABLE,
  SCHEDULER_UNAVAILABLE,
  ORCHESTRATOR_UNAVAILABLE,
  TIMESERIES_UNAVAILABLE,
  VECTOR_UNAVAILABLE,
} from './refusal_status.ts';

// respondsTo matches the response to a request with the given method whose
// URL path equals `path` (a string) or matches it (a RegExp). The query string
// is ignored.
export function respondsTo(method: string, path: string | RegExp): (resp: Response) => boolean {
  const want = method.toUpperCase();
  return (resp: Response): boolean => {
    if (resp.request().method() !== want) return false;
    const pathname = new URL(resp.url()).pathname;
    return typeof path === 'string' ? pathname === path : path.test(pathname);
  };
}

// daemonErrorMessage reads the error message the SDK shows for a non-2xx
// answer: the JSON body's `error` or `message` field, else the body text,
// else the status text.
async function daemonErrorMessage(resp: Response): Promise<string> {
  const text = (await resp.text().catch(() => '')).trim();
  try {
    const body = JSON.parse(text) as { error?: unknown; message?: unknown };
    if (typeof body.error === 'string' && body.error !== '') return body.error;
    if (typeof body.message === 'string' && body.message !== '') return body.message;
  } catch {
    // Not JSON: fall through to the text.
  }
  return text !== '' ? text : resp.statusText();
}

// expectDaemonRefusal asserts the daemon refused the request with one of the
// endpoint's expected statuses (`allowed`; any other status throws) and
// the dialog's error alert shows the daemon's error message. It returns the
// message for the test's `refused` annotation. A 2xx answer with the alert
// visible fails: the client failed after a successful answer.
export async function expectDaemonRefusal(
  resp: Response,
  alert: Locator,
  expected: ExpectedRefusal,
): Promise<string> {
  const what = `${resp.request().method()} ${new URL(resp.url()).pathname}`;
  expect(
    resp.ok(),
    `${what} answered ${resp.status()}, yet the view shows an error: the client failed after a successful answer`,
  ).toBe(false);
  const message = await daemonErrorMessage(resp);
  checkRefusal(what, resp.status(), message, expected);
  await expect(alert, `the alert shows the daemon's error for ${what} (${resp.status()})`).toContainText(message);
  return `${what} answered ${resp.status()}: ${message}`;
}

// expectDaemonSuccess asserts the daemon answered the request with a 2xx.
export function expectDaemonSuccess(resp: Response): void {
  const what = `${resp.request().method()} ${new URL(resp.url()).pathname}`;
  expect(resp.ok(), `${what} answered ${resp.status()}`).toBe(true);
}
