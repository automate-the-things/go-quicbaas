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
 * Capabilities store: which optional features are unavailable on the
 * connected node, and why. Views record a reason when a call fails with one
 * (see lib/capabilities.ts unavailableReason) and clear it before retrying.
 * No network calls are made here.
 */

import type { Feature, Unavailable } from '../lib/capabilities.ts';

const state: { unavailable: Partial<Record<Feature, Unavailable>> } = $state({ unavailable: {} });

export const capabilities = {
  unavailable(f: Feature): Unavailable | undefined {
    return state.unavailable[f];
  },
  markUnavailable(f: Feature, r: Unavailable): void {
    state.unavailable[f] = r;
  },
  clear(f: Feature): void {
    delete state.unavailable[f];
  },
  reset(): void {
    state.unavailable = {};
  },
};
