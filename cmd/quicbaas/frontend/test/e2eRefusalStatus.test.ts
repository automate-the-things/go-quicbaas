/**
 * Regression test for the E2E refusal check (issue #2577).
 *
 * A refusal counts only when the daemon answers one of the endpoint's own
 * (status, error message) pairs; the same status with another message,
 * another status with the right message, and any other status (2xx
 * included) must fail the check.
 */
import { describe, it, expect } from 'vitest';
import {
  checkRefusal,
  type ExpectedRefusal,
  ACCOUNTS_UNAVAILABLE,
  MESSAGING_UNAVAILABLE,
  OBJECTS_UNAVAILABLE,
  SCHEDULER_UNAVAILABLE,
  ORCHESTRATOR_UNAVAILABLE,
  TIMESERIES_UNAVAILABLE,
  VECTOR_UNAVAILABLE,
} from './e2e/fixtures/refusal_status.ts';

const WHAT = 'POST /api/v1/example';

// The exact daemon answers, taken from pkg/api/rest.
const CASES: [string, ExpectedRefusal, [number, string][]][] = [
  ['ACCOUNTS_UNAVAILABLE', ACCOUNTS_UNAVAILABLE, [[503, 'account service unavailable']]],
  ['MESSAGING_UNAVAILABLE', MESSAGING_UNAVAILABLE, [[501, 'messaging notification service is not configured']]],
  ['OBJECTS_UNAVAILABLE', OBJECTS_UNAVAILABLE, [[503, 'object storage service not available']]],
  ['SCHEDULER_UNAVAILABLE', SCHEDULER_UNAVAILABLE, [[500, 'scheduler service not available']]],
  ['ORCHESTRATOR_UNAVAILABLE', ORCHESTRATOR_UNAVAILABLE, [[503, 'orchestrator service not available']]],
  ['TIMESERIES_UNAVAILABLE', TIMESERIES_UNAVAILABLE, [
    [501, 'timeseries support not compiled - build with -tags timeseries'],
    [500, 'timeseries service not available'],
  ]],
  ['VECTOR_UNAVAILABLE', VECTOR_UNAVAILABLE, [[503, 'vector service not available']]],
];

describe('checkRefusal', () => {
  describe.each(CASES)('%s', (_name, expected, pairs) => {
    it('holds exactly the daemon pairs', () => {
      expect(expected.map((p) => p.status)).toEqual(pairs.map(([s]) => s));
    });

    it.each(pairs)('accepts %i with its exact message', (status, message) => {
      expect(() => checkRefusal(WHAT, status, message, expected)).not.toThrow();
    });

    it.each(pairs)('rejects %i with another message', (status, message) => {
      for (const other of ['service unavailable', `${message} (proxy)`, `x${message}`, '']) {
        expect(() => checkRefusal(WHAT, status, other, expected)).toThrow(
          new RegExp(`${WHAT} answered ${status}.*not an expected refusal`),
        );
      }
    });

    it.each(pairs)('rejects another status with the message of %i', (status, message) => {
      for (const other of [500, 501, 503].filter((s) => !expected.some((p) => p.status === s))) {
        expect(() => checkRefusal(WHAT, other, message, expected)).toThrow(new RegExp(`answered ${other}`));
      }
      expect(status).toBeGreaterThan(0);
    });

    it.each([400, 401, 404, 200, 204])('rejects %i', (status) => {
      for (const [, message] of pairs) {
        expect(() => checkRefusal(WHAT, status, message, expected)).toThrow(
          new RegExp(`${WHAT} answered ${status}.*expected one of \\[${expected[0].status} `),
        );
      }
    });
  });

  it('rejects every answer when the expected list is empty', () => {
    expect(() => checkRefusal(WHAT, 503, 'vector service not available', [])).toThrow(
      /answered 503 "vector service not available".*expected one of \[\]/,
    );
  });
});
