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
 * Parsing of the daemon address the Connection view switches to.
 *
 * In a browser the SDK client's REST address is the origin of the page: the
 * session this page holds was issued by that daemon, and its bearer is never
 * sent to any other origin. Switching the address therefore loads the web UI
 * the other daemon serves, which runs its own login. An address is accepted
 * only as a bare http(s) origin (an optional trailing "/ui" or "/ui/" is
 * tolerated); credentials, other paths, queries and fragments are refused.
 */

export type DaemonAddress =
  | { ok: true; origin: string }
  | { ok: false; error: string };

/** The path the daemon serves its web UI under. */
export const UI_PATH = '/ui/';

/**
 * parseDaemonAddress validates what the user typed and returns the daemon's
 * origin. A value without a scheme is read as https.
 */
export function parseDaemonAddress(input: string): DaemonAddress {
  const raw = input.trim();
  if (raw === '') return { ok: false, error: 'Enter the daemon address, for example https://quicbaas.example:8443' };

  const withScheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(raw) ? raw : `https://${raw}`;
  let u: URL;
  try {
    u = new URL(withScheme);
  } catch {
    return { ok: false, error: 'Not a valid address' };
  }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') {
    return { ok: false, error: 'Only http and https addresses are supported in the browser' };
  }
  if (u.hostname === '') return { ok: false, error: 'The address has no host' };
  if (u.username !== '' || u.password !== '') {
    return { ok: false, error: 'The address must not carry credentials' };
  }
  if (u.search !== '' || u.hash !== '') {
    return { ok: false, error: 'The address must not carry a query or fragment' };
  }
  const path = u.pathname;
  if (path !== '/' && path !== '/ui' && path !== '/ui/') {
    return { ok: false, error: 'Give the daemon origin only (scheme, host and port), without a path' };
  }
  return { ok: true, origin: u.origin };
}

/** daemonUIURL is the URL of the Connection view on the daemon at origin. */
export function daemonUIURL(origin: string): string {
  return `${origin}${UI_PATH}#/connection`;
}
