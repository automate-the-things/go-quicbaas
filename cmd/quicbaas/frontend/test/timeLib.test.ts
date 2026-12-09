/**
 * timeLib.test.ts
 *
 * The shared timestamp helpers (src/lib/time.ts).
 *
 * hasInstant is pinned directly rather than through a rendered view because
 * the bug it guards against is silent: Go's zero time is a syntactically valid
 * date, so every formatter renders it and nothing fails loudly (#550).
 */

import { describe, it, expect } from 'vitest';
import {
  hasInstant,
  toMillis,
  formatDateTime,
  formatTimeOnly,
  formatRelative,
} from '../src/lib/time.ts';

describe('hasInstant', () => {
  it('rejects Go’s zero time, which reaches the browser as a real date', () => {
    // Measured on the burn-in node: `retry_not_before` is a time.Time that
    // omitempty does NOT omit, so a task with no deferral shipped
    // "0001-01-01T00:00:00Z" and the view rendered "12/31/1" as though the
    // server had decided something.
    expect(hasInstant('0001-01-01T00:00:00Z')).toBe(false);
  });

  it('accepts a real timestamp', () => {
    expect(hasInstant('2026-09-05T01:55:26.478484118Z')).toBe(true);
  });

  it('treats absent, null and empty as absent', () => {
    expect(hasInstant(undefined)).toBe(false);
    expect(hasInstant(null)).toBe(false);
    expect(hasInstant('')).toBe(false);
  });

  it('treats a numeric zero as absent — an int64 UnixNano that was never set', () => {
    // The generic Task model carries `retry_not_before` as int64 nanoseconds
    // with omitempty; when it is present it is 0 only because nothing set it.
    expect(hasInstant(0)).toBe(false);
    expect(hasInstant(-1)).toBe(false);
    expect(hasInstant(Number.NaN)).toBe(false);
  });

  it('accepts a positive numeric timestamp in any unit', () => {
    expect(hasInstant(1_778_017_609)).toBe(true);
    expect(hasInstant(1_778_017_609_149_476_600)).toBe(true);
  });
});

describe('formatters and Go zero time', () => {
  // Go writes a time.Time that was never set as 0001-01-01T00:00:00Z; as a
  // Unix value that is -62135596800 seconds, or -62135596800000 ms.
  const zeroStrings = ['0001-01-01T00:00:00Z', '0001-01-01T00:00:00.000Z'];

  it('toMillis returns null for the zero time as a string', () => {
    expect(toMillis('0001-01-01T00:00:00Z')).toBeNull();
  });

  it('toMillis returns null for the zero time in Unix seconds', () => {
    expect(toMillis(-62135596800)).toBeNull();
  });

  it('toMillis returns null for the zero time in Unix milliseconds', () => {
    expect(toMillis(-62135596800000)).toBeNull();
  });

  for (const zero of zeroStrings) {
    it(`formatDateTime renders ${zero} as an em-dash`, () => {
      expect(formatDateTime(zero)).toBe('—');
    });

    it(`formatTimeOnly renders ${zero} as an em-dash`, () => {
      expect(formatTimeOnly(zero)).toBe('—');
    });

    it(`formatRelative renders ${zero} as an em-dash`, () => {
      expect(formatRelative(zero)).toBe('—');
    });
  }

  it('formatDateTime still renders a real instant', () => {
    expect(formatDateTime('2026-05-05T22:22:57Z')).not.toBe('—');
  });
});
