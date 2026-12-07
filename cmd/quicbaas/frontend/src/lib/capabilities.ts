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
 * Capability classification shared by every view that gates its controls on
 * an optional subsystem. unavailableReason() reads the server's existing
 * error responses and the SDK's transport refusal; the capabilities store
 * (stores/capabilities.svelte.ts) records the result per feature.
 */

import { APIError, TransportNotSupportedError } from '@quicbaas/sdk';

export type Feature = 'timeseries' | 'objects' | 'sdlc';

export type Unavailable =
  | { kind: 'server' }
  | { kind: 'transport'; transport: string; detail: string };

export const FEATURES: Record<Feature, { label: string; disabledTitle: string; env: string; configKey: string }> = {
  timeseries: {
    label: 'Time series storage',
    disabledTitle: 'Time series subsystem is not enabled on this node',
    env: 'QUICBAAS_TIMESERIES_ENABLED=true',
    configKey: 'timeseries.enabled: true',
  },
  objects: {
    label: 'Object storage',
    disabledTitle: 'Object storage subsystem is not enabled on this node',
    env: 'QUICBAAS_OBJECTSTORAGE_ENABLED=true',
    configKey: 'object_storage.enabled: true',
  },
  sdlc: {
    label: 'The SDLC module',
    disabledTitle: 'The SDLC module is not running on this node',
    env: 'QUICBAAS_SDLC_ENABLED=true',
    configKey: 'sdlc.enabled: true',
  },
};

const UNAVAILABLE_PHRASES = ['not available', 'not configured', 'not compiled', 'not running on this node'];

/**
 * unavailableReason returns why a feature is unavailable when err says so,
 * or null when err is an ordinary error the view should show as one.
 */
export function unavailableReason(err: unknown): Unavailable | null {
  if (err instanceof TransportNotSupportedError) {
    return { kind: 'transport', transport: err.transport, detail: err.reason };
  }
  if (!(err instanceof APIError)) return null;
  if (err.status === 501) return { kind: 'server' };
  if (err.status === 408 || err.status === 500 || err.status === 503) {
    const msg = err.message.toLowerCase();
    if (UNAVAILABLE_PHRASES.some((p) => msg.includes(p))) return { kind: 'server' };
  }
  return null;
}
