/**
 * Regression test for the E2E refusal check (issue #2577).
 *
 * A refusal counts only when the daemon answers one of the endpoint's
 * expected statuses (501 or 503 for a subsystem that is not compiled or not
 * configured); any other status, 2xx included, must fail the check.
 */
import { describe, it, expect } from 'vitest';
import { checkRefusalStatus, SUBSYSTEM_UNAVAILABLE } from './e2e/fixtures/refusal_status.ts';

const WHAT = 'POST /api/v1/timeseries/write';

describe('checkRefusalStatus', () => {
  it('lists 501 and 503 as the subsystem-unavailable statuses', () => {
    expect([...SUBSYSTEM_UNAVAILABLE]).toEqual([501, 503]);
  });

  it.each([501, 503])('accepts %i with SUBSYSTEM_UNAVAILABLE', (status) => {
    expect(() => checkRefusalStatus(WHAT, status, SUBSYSTEM_UNAVAILABLE)).not.toThrow();
  });

  it.each([400, 401, 404, 500, 200])('rejects %i and names the status', (status) => {
    expect(() => checkRefusalStatus(WHAT, status, SUBSYSTEM_UNAVAILABLE)).toThrow(
      new RegExp(`${WHAT}.*answered ${status}.*501, 503`),
    );
  });

  it('rejects every status when the allowed list is empty', () => {
    expect(() => checkRefusalStatus(WHAT, 503, [])).toThrow(/answered 503/);
  });
});
