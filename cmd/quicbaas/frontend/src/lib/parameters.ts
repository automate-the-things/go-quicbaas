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
 * Helpers for the Parameters view. The parameter store carries a value as
 * bytes, base64-encoded in JSON; the view edits text, so these convert
 * between the two by the parameter's type and parse the tag field.
 */

const BASE64 = /^[A-Za-z0-9+/]*={0,2}$/;

function bytesToBase64(bytes: Uint8Array): string {
  let bin = '';
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin);
}

function base64ToBytes(b64: string): Uint8Array {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

/**
 * encodeParameterValue turns the text a user typed into the base64 value
 * the server stores. A binary value is typed as base64 already; a number or
 * JSON value must parse as one, so a typo is refused before the request.
 */
export function encodeParameterValue(text: string, type: string): string {
  if (type === 'binary') {
    const b64 = text.replace(/\s+/g, '');
    if (b64.length % 4 !== 0 || !BASE64.test(b64)) {
      throw new Error('A binary value must be base64.');
    }
    return b64;
  }
  if (type === 'number' && (text.trim() === '' || !Number.isFinite(Number(text)))) {
    throw new Error('A number value must be a number.');
  }
  if (type === 'json') {
    try {
      JSON.parse(text);
    } catch {
      throw new Error('A json value must be valid JSON.');
    }
  }
  return bytesToBase64(new TextEncoder().encode(text));
}

/**
 * decodeParameterValue renders a stored value as text: UTF-8 for a text
 * type, base64 for a binary one or for bytes that are not UTF-8. An absent
 * value (a listing without values) renders as ''.
 */
export function decodeParameterValue(b64: string | undefined, type: string): string {
  if (!b64) return '';
  if (type === 'binary') return b64;
  try {
    return new TextDecoder('utf-8', { fatal: true }).decode(base64ToBytes(b64));
  } catch {
    return b64;
  }
}

/**
 * parseTags reads "env=prod, team=core" (commas or newlines between pairs)
 * into a tag map. A pair without '=' or with an empty key is skipped.
 */
export function parseTags(text: string): Record<string, string> {
  const tags: Record<string, string> = {};
  for (const pair of text.split(/[,\n]/)) {
    const eq = pair.indexOf('=');
    if (eq < 0) continue;
    const key = pair.slice(0, eq).trim();
    if (key === '') continue;
    tags[key] = pair.slice(eq + 1).trim();
  }
  return tags;
}

/** formatTags writes a tag map back as "k=v, k=v", keys sorted. */
export function formatTags(tags: Record<string, string> | undefined): string {
  if (!tags) return '';
  return Object.keys(tags)
    .sort()
    .map((k) => `${k}=${tags[k]}`)
    .join(', ');
}
