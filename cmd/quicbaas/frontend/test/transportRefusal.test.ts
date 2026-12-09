import { describe, it, expect } from 'vitest';
import { TransportNotSupportedError, GrpcWebNotImplementedError } from '@quicbaas/sdk';
import { isTransportRefusal } from '../src/lib/transportRefusal.ts';

describe('isTransportRefusal', () => {
  it('recognises the SDK refusal of a family the transport does not carry', () => {
    expect(isTransportRefusal(new TransportNotSupportedError('wails', 'backups', 'no Wails binding', 'list'))).toBe(true);
  });

  it('recognises the gRPC-Web refusal', () => {
    expect(isTransportRefusal(new GrpcWebNotImplementedError('backups.list'))).toBe(true);
  });

  it('does not take a plain Error for a refusal', () => {
    expect(isTransportRefusal(new Error('boom'))).toBe(false);
  });

  it('does not take an HTTP 503 for a refusal', () => {
    expect(isTransportRefusal({ status: 503, message: 'Service Unavailable' })).toBe(false);
  });

  it('does not take null or a string for a refusal', () => {
    expect(isTransportRefusal(null)).toBe(false);
    expect(isTransportRefusal('wails transport does not carry backups')).toBe(false);
  });
});
