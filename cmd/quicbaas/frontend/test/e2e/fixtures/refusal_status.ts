/**
 * fixtures/refusal_status.ts
 *
 * The status check behind `expectDaemonRefusal` (fixtures/refusal.ts), kept
 * free of imports so the vitest unit test can load it without Playwright.
 *
 * A refusal counts only when the daemon answers one of the endpoint's
 * expected statuses. Any other non-2xx (a 400 from a client serialization
 * bug, a 401, a 404 from a wrong path, a 500) is a failure, not a refusal.
 */

// SUBSYSTEM_UNAVAILABLE is what the daemon answers for a subsystem that is
// not compiled in (501) or not configured (503).
export const SUBSYSTEM_UNAVAILABLE: readonly number[] = [501, 503];

// checkRefusalStatus throws unless `status` is one of `allowed`; an empty
// `allowed` list throws too, since no status can then count as a refusal.
export function checkRefusalStatus(what: string, status: number, allowed: readonly number[]): void {
  if (allowed.length === 0 || !allowed.includes(status)) {
    throw new Error(
      `${what} answered ${status}, which is not an expected refusal status (expected one of [${allowed.join(', ')}])`,
    );
  }
}
