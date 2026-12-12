/**
 * Copyright (c) 2025 Jeremy Hahn
 * Copyright (c) 2025 Automate The Things, LLC
 *
 * This file is part of go-quicbaas.
 *
 * go-quicbaas is dual-licensed:
 *
 * 1. GNU Affero General Public License v3.0 (AGPL-3.0)
 *    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
 *
 * 2. Commercial License
 *    Contact licensing@automatethethings.com for commercial licensing options.
 */

/**
 * Helpers for the Cache view: what a configuration edit sends, and how the
 * hit rate reads.
 */

import type { CacheConfigResponse, CacheConfigUpdateRequest } from '@quicbaas/sdk';

const WHOLE = /^\d+$/;

function whole(text: string): number | null {
  const t = text.trim();
  if (!WHOLE.test(t)) return null;
  const n = Number(t);
  return Number.isSafeInteger(n) ? n : null;
}

/**
 * cacheConfigChanges reads the form's size and TTL text against the
 * configuration the server returned and gives the update to send: only the
 * fields whose value changed, so an untouched field is left as the server
 * has it. The server refuses a size below 1 and a negative TTL (a TTL of 0
 * means entries do not expire); a value it would refuse, or one that is not
 * a whole number, throws with the reason, before any request.
 */
export function cacheConfigChanges(
  current: CacheConfigResponse,
  sizeText: string,
  ttlText: string,
): CacheConfigUpdateRequest {
  const size = whole(sizeText);
  if (size === null || size < 1) {
    throw new Error('The L1 size must be a whole number of entries, 1 or more.');
  }
  const ttl = whole(ttlText);
  if (ttl === null) {
    throw new Error('The L1 TTL must be a whole number of seconds, 0 or more.');
  }
  const req: CacheConfigUpdateRequest = {};
  if (size !== current.l1_size) req.l1_size = size;
  if (ttl !== current.l1_ttl_seconds) req.l1_ttl_seconds = ttl;
  return req;
}

/**
 * formatHitRate renders the server's hit rate (a fraction) as a percentage,
 * or '-' before the cache has answered any lookup, where a rate of 0 would
 * read as a cache that always misses.
 */
export function formatHitRate(hits: number, misses: number, rate: number): string {
  if (hits + misses === 0) return '-';
  return `${(rate * 100).toFixed(1)}%`;
}
