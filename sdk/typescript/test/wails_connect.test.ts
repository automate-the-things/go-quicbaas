// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// Tests for the Wails connection client.
//
// The desktop binding's Connect takes the address, the transport and the
// tenant (cmd/quicbaas/bindings_connection.go). The SDK must pass all three
// so the desktop app opens the transport the caller chose (#2581).

import { afterEach, describe, expect, it, vi } from 'vitest';
import { WailsClient } from '../src/wails.js';

function installWindow(connect: (...args: unknown[]) => Promise<unknown>): void {
  Object.defineProperty(globalThis, 'window', {
    value: {
      go: {
        main: {
          ConnectionBinding: { Connect: connect, Disconnect: vi.fn().mockResolvedValue(undefined) },
          OrchestratorBinding: {},
          SessionBinding: {},
        },
      },
      runtime: { EventsOn: vi.fn(), EventsOff: vi.fn() },
    },
    writable: true,
    configurable: true,
  });
}

describe('WailsConnectionClient.connect', () => {
  afterEach(() => {
    Object.defineProperty(globalThis, 'window', { value: undefined, writable: true, configurable: true });
  });

  it('passes the address, transport and tenant to the binding', async () => {
    const connect = vi.fn().mockResolvedValue(undefined);
    installWindow(connect);
    const conn = new WailsClient().connection;

    await conn.connect('127.0.0.1:8443', 'quic', 't1');

    expect(connect).toHaveBeenCalledWith('127.0.0.1:8443', 'quic', 't1');
    expect(conn.isConnected()).toBe(true);
    expect(conn.getAddress()).toBe('127.0.0.1:8443');
  });

  it('defaults to gRPC and no tenant', async () => {
    const connect = vi.fn().mockResolvedValue(undefined);
    installWindow(connect);
    const conn = new WailsClient().connection;

    await conn.connect('127.0.0.1:8443');

    expect(connect).toHaveBeenCalledWith('127.0.0.1:8443', 'grpc', '');
  });

  it('clears its state when the binding refuses', async () => {
    const connect = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce('unsupported transport');
    installWindow(connect);
    const conn = new WailsClient().connection;
    await conn.connect('127.0.0.1:8443', 'quic', 't1');

    await expect(conn.connect('127.0.0.1:8443', 'bogus', 't1')).rejects.toBe('unsupported transport');

    expect(conn.isConnected()).toBe(false);
    expect(conn.getAddress()).toBe('');
  });
});
