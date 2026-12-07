/**
 * capabilities.test.ts
 *
 * Verifies that unavailableReason() classifies a subsystem-unavailable server
 * response or a transport refusal, leaves ordinary errors alone, and that the
 * capabilities store records, clears and resets per-feature reasons.
 */

import { describe, it, expect, beforeEach } from 'vitest';
import { APIError, TransportNotSupportedError } from '@quicbaas/sdk';
import { unavailableReason, type Unavailable } from '../src/lib/capabilities.ts';
import { capabilities } from '../src/stores/capabilities.svelte.ts';

describe('unavailableReason', () => {
  it('returns server for 503 not configured', () => {
    expect(unavailableReason(new APIError(503, 'timeseries storage service not configured'))).toEqual({ kind: 'server' });
  });

  it('returns server for 500 not available', () => {
    expect(unavailableReason(new APIError(500, 'object storage not available'))).toEqual({ kind: 'server' });
  });

  it('returns server for 408 not available', () => {
    expect(unavailableReason(new APIError(408, 'timeseries service not available'))).toEqual({ kind: 'server' });
  });

  it('returns server for not compiled', () => {
    expect(unavailableReason(new APIError(503, 'timeseries not compiled into this build'))).toEqual({ kind: 'server' });
    expect(unavailableReason(new APIError(503, 'the sdlc module is not running on this node'))).toEqual({ kind: 'server' });
  });

  it('returns server for any 501 Not Implemented', () => {
    expect(unavailableReason(new APIError(501, 'anything'))).toEqual({ kind: 'server' });
  });

  it('returns null for a generic 500', () => {
    expect(unavailableReason(new APIError(500, 'internal server error'))).toBeNull();
  });

  it('returns null for 404', () => {
    expect(unavailableReason(new APIError(404, 'not found'))).toBeNull();
  });

  it('returns null for a plain Error', () => {
    expect(unavailableReason(new Error('x'))).toBeNull();
  });

  it('returns transport for TransportNotSupportedError', () => {
    const err = new TransportNotSupportedError('grpc-web', 'timeseries', 'no gRPC-Web service', 'listMetrics');
    expect(unavailableReason(err)).toEqual({ kind: 'transport', transport: 'grpc-web', detail: 'no gRPC-Web service' });
  });
});

describe('capabilities store', () => {
  beforeEach(() => {
    capabilities.reset();
  });

  it('records and returns a reason per feature', () => {
    const r: Unavailable = { kind: 'server' };
    capabilities.markUnavailable('timeseries', r);
    expect(capabilities.unavailable('timeseries')).toEqual(r);
    expect(capabilities.unavailable('objects')).toBeUndefined();
  });

  it('clear() makes a feature available again', () => {
    capabilities.markUnavailable('timeseries', { kind: 'server' });
    capabilities.clear('timeseries');
    expect(capabilities.unavailable('timeseries')).toBeUndefined();
  });

  it('reset() clears every feature', () => {
    capabilities.markUnavailable('timeseries', { kind: 'server' });
    capabilities.markUnavailable('objects', { kind: 'transport', transport: 'grpc-web', detail: 'd' });
    capabilities.reset();
    expect(capabilities.unavailable('timeseries')).toBeUndefined();
    expect(capabilities.unavailable('objects')).toBeUndefined();
  });
});
