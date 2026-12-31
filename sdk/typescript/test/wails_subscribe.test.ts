// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// Tests for WailsOrchestratorClient: session subscribe, spawn, history.

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import type { SessionEventEnvelope, SubscribeSessionEventsRequest } from '../src/types.js';
import { WailsClient } from '../src/wails.js';
import { ConnectionError } from '../src/errors.js';

// ---------------------------------------------------------------------------
// Window / Wails stub setup
// ---------------------------------------------------------------------------

type EventCallback = (...args: unknown[]) => void;

interface WailsWindowStub {
  go: {
    main: {
      ConnectionBinding: {
        Connect: ReturnType<typeof vi.fn>;
        Disconnect: ReturnType<typeof vi.fn>;
      };
      OrchestratorBinding: Record<string, ReturnType<typeof vi.fn>>;
      SessionBinding: {
        Subscribe: ReturnType<typeof vi.fn>;
        Unsubscribe: ReturnType<typeof vi.fn>;
        GetHistory: ReturnType<typeof vi.fn>;
        Spawn: ReturnType<typeof vi.fn>;
        Prompt: ReturnType<typeof vi.fn>;
        Close: ReturnType<typeof vi.fn>;
      };
    };
  };
  runtime: {
    EventsOn: ReturnType<typeof vi.fn>;
    EventsOff: ReturnType<typeof vi.fn>;
  };
}

// goSubscribe is SessionBinding.Subscribe as the Go binding declares it:
// two positional arguments, a session ID string and a sequence number.
function goSubscribe(...args: unknown[]): Promise<SessionEventEnvelope[]> {
  if (args.length !== 2 || typeof args[0] !== 'string' || typeof args[1] !== 'number') {
    return Promise.reject(new Error('SessionBinding.Subscribe takes (sessionID string, fromSeq uint64)'));
  }
  return Promise.resolve([]);
}

// goUnsubscribe is SessionBinding.Unsubscribe(sessionID string).
function goUnsubscribe(...args: unknown[]): Promise<void> {
  if (args.length !== 1 || typeof args[0] !== 'string') {
    return Promise.reject(new Error('SessionBinding.Unsubscribe takes (sessionID string)'));
  }
  return Promise.resolve();
}

function makeWailsStub(): WailsWindowStub {
  const eventListeners: Map<string, EventCallback> = new Map();

  return {
    go: {
      main: {
        ConnectionBinding: {
          Connect: vi.fn().mockResolvedValue(undefined),
          Disconnect: vi.fn().mockResolvedValue(undefined),
        },
        OrchestratorBinding: {},
        SessionBinding: {
          // The Go contract: Subscribe(sessionID string, fromSeq uint64) and
          // Unsubscribe(sessionID string). Wails rejects any other shape.
          Subscribe: vi.fn(goSubscribe),
          Unsubscribe: vi.fn(goUnsubscribe),
          GetHistory: vi.fn().mockResolvedValue({ events: [], next_seq: 0 }),
          Spawn: vi.fn().mockResolvedValue({ session_id: 'spawned', backend: 'claude' }),
          Prompt: vi.fn().mockResolvedValue({ session_id: 's', response: 'ok', done: true }),
          Close: vi.fn().mockResolvedValue({ session_id: 's', closed: true }),
        },
      },
    },
    runtime: {
      EventsOn: vi.fn((topic: string, cb: EventCallback) => {
        eventListeners.set(topic, cb);
        // Return an unsubscribe function.
        return () => eventListeners.delete(topic);
      }),
      EventsOff: vi.fn((topic: string) => eventListeners.delete(topic)),
    },
  };
}

// Consumes up to `count` items from an AsyncIterable, then stops.
async function takeN<T>(iter: AsyncIterable<T>, n: number): Promise<T[]> {
  const results: T[] = [];
  for await (const item of iter) {
    results.push(item);
    if (results.length >= n) break;
  }
  return results;
}

async function collectAll<T>(iter: AsyncIterable<T>): Promise<T[]> {
  const results: T[] = [];
  for await (const item of iter) {
    results.push(item);
  }
  return results;
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe('WailsOrchestratorClient.subscribeSession', () => {
  let stub: WailsWindowStub;
  let client: WailsClient;

  beforeEach(() => {
    stub = makeWailsStub();
    Object.defineProperty(globalThis, 'window', {
      value: stub,
      writable: true,
      configurable: true,
    });
    client = new WailsClient();
  });

  afterEach(() => {
    Object.defineProperty(globalThis, 'window', {
      value: undefined,
      writable: true,
      configurable: true,
    });
    vi.clearAllMocks();
  });

  it('replays history page by page through SessionBinding.GetHistory when follow=false', async () => {
    const ev = (sequence: number): SessionEventEnvelope => ({
      session_id: 'sess', sequence, payload_json: { kind: 'output' }, timestamp: new Date().toISOString(), from_replay: true,
    });
    stub.go.main.SessionBinding.GetHistory
      .mockResolvedValueOnce({ events: [ev(1), ev(2)], next_seq: 3 })
      .mockResolvedValueOnce({ events: [ev(3)], next_seq: 0 });

    const req: SubscribeSessionEventsRequest = {
      session_id: 'sess',
      from_sequence: 1,
      follow: false,
    };
    const events = await collectAll(client.orchestrator.subscribeSession(req));

    expect(events.map((e) => e.sequence)).toEqual([1, 2, 3]);
    expect(stub.go.main.SessionBinding.GetHistory).toHaveBeenNthCalledWith(1, { tenant_id: undefined, session_id: 'sess', from_sequence: 1 });
    expect(stub.go.main.SessionBinding.GetHistory).toHaveBeenNthCalledWith(2, { tenant_id: undefined, session_id: 'sess', from_sequence: 3 });
    // A stream that does not follow opens no live Go subscription.
    expect(stub.go.main.SessionBinding.Subscribe).not.toHaveBeenCalled();
  });

  it('calls SessionBinding.Subscribe with the Go signature and Unsubscribe on cleanup', async () => {
    const controller = new AbortController();
    const req: SubscribeSessionEventsRequest = {
      session_id: 'sess-go',
      from_sequence: 5,
      follow: true,
      signal: controller.signal,
    };

    const iter = client.orchestrator.subscribeSession(req)[Symbol.asyncIterator]();
    const first = iter.next();
    await new Promise((r) => setTimeout(r, 0));
    controller.abort();
    // The stub rejects any other argument shape, so this resolves only when
    // the call matched Subscribe(sessionID string, fromSeq uint64).
    await expect(first).resolves.toEqual({ value: undefined, done: true });

    expect(stub.go.main.SessionBinding.Subscribe).toHaveBeenCalledWith('sess-go', 5);
    expect(stub.go.main.SessionBinding.Unsubscribe).toHaveBeenCalledWith('sess-go');
  });

  it('returns after replay when follow=false, no runtime listener registered', async () => {
    stub.go.main.SessionBinding.Subscribe.mockResolvedValue([]);

    const req: SubscribeSessionEventsRequest = {
      session_id: 'sess-no-follow',
      follow: false,
    };
    const events = await collectAll(client.orchestrator.subscribeSession(req));

    expect(events).toHaveLength(0);
    // EventsOn must not be called when follow=false.
    expect(stub.runtime.EventsOn).not.toHaveBeenCalled();
  });

  it('registers EventsOn listener for the correct topic when follow=true', async () => {
    stub.go.main.SessionBinding.Subscribe.mockResolvedValue([]);

    const controller = new AbortController();
    const req: SubscribeSessionEventsRequest = {
      session_id: 'sess-live',
      follow: true,
      signal: controller.signal,
    };

    // Start the subscription but do not await — we abort immediately.
    const iterPromise = collectAll(client.orchestrator.subscribeSession(req));
    // Give the generator a tick to register the event listener.
    await new Promise((r) => setTimeout(r, 0));

    expect(stub.runtime.EventsOn).toHaveBeenCalledWith(
      'session-event:sess-live',
      expect.any(Function),
    );

    controller.abort();
    // The generator must exit cleanly on abort.
    const events = await iterPromise;
    expect(Array.isArray(events)).toBe(true);
  });

  it('yields live events emitted via the event bus after replay', async () => {
    stub.go.main.SessionBinding.Subscribe.mockResolvedValue([]);

    const controller = new AbortController();
    const req: SubscribeSessionEventsRequest = {
      session_id: 'sess-push',
      follow: true,
      signal: controller.signal,
    };

    // Capture the registered EventsOn callback so we can drive it manually.
    // Use an object wrapper to avoid TypeScript narrowing busCallback to null
    // across the async boundary.
    const captured: { cb: EventCallback | null } = { cb: null };
    stub.runtime.EventsOn.mockImplementation((topic: string, cb: EventCallback) => {
      if (topic !== 'session-event:sess-push') return () => {};
      captured.cb = cb;
      return () => { captured.cb = null; };
    });

    const liveEvent: SessionEventEnvelope = {
      session_id: 'sess-push',
      sequence: 10,
      payload_json: { kind: 'live' },
      timestamp: new Date().toISOString(),
    };

    // Collect one live event then abort.
    const collectPromise = takeN(client.orchestrator.subscribeSession(req), 1);
    // Wait for listener registration.
    await new Promise((r) => setTimeout(r, 0));

    // Emit a live event via the bus.
    captured.cb?.(liveEvent);

    const events = await collectPromise;
    controller.abort();

    expect(events).toHaveLength(1);
    expect(events[0].sequence).toBe(10);
  });

  it('calls the unsub function on generator return', async () => {
    stub.go.main.SessionBinding.Subscribe.mockResolvedValue([]);

    let unsubCalled = false;
    stub.runtime.EventsOn.mockReturnValue(() => { unsubCalled = true; });

    const controller = new AbortController();
    const req: SubscribeSessionEventsRequest = {
      session_id: 'sess-unsub',
      follow: true,
      signal: controller.signal,
    };

    const iter = client.orchestrator.subscribeSession(req);
    await new Promise((r) => setTimeout(r, 0));
    controller.abort();
    await iter[Symbol.asyncIterator]().next();

    // The unsub function must eventually be called when the generator exits.
    await new Promise((r) => setTimeout(r, 0));
    expect(unsubCalled).toBe(true);
  });

  it('rejects after the queued events when the binding emits the stream error topic', async () => {
    stub.go.main.SessionBinding.Subscribe.mockResolvedValue([]);

    const listeners = new Map<string, EventCallback>();
    const unsubscribed: string[] = [];
    stub.runtime.EventsOn.mockImplementation((topic: string, cb: EventCallback) => {
      listeners.set(topic, cb);
      return () => { unsubscribed.push(topic); };
    });

    const req: SubscribeSessionEventsRequest = { session_id: 'sess-broken', follow: true };
    const received: SessionEventEnvelope[] = [];
    // The consumer is written the way sessionStore is: for await with a catch.
    const consumed = (async () => {
      try {
        for await (const ev of client.orchestrator.subscribeSession(req)) {
          received.push(ev);
        }
        return null;
      } catch (err: unknown) {
        return err;
      }
    })();
    await new Promise((r) => setTimeout(r, 0));

    expect(listeners.has('session-event:sess-broken:error')).toBe(true);
    listeners.get('session-event:sess-broken')?.({
      session_id: 'sess-broken',
      sequence: 4,
      payload_json: { kind: 'output' },
      timestamp: new Date().toISOString(),
    });
    listeners.get('session-event:sess-broken:error')?.({
      session_id: 'sess-broken',
      error: 'stream reset by peer',
    });

    const err = await consumed;
    expect(err).toBeInstanceOf(ConnectionError);
    expect((err as Error).message).toContain('stream reset by peer');
    expect(received.map((e) => e.sequence)).toEqual([4]);
    expect(unsubscribed.sort()).toEqual([
      'session-event:sess-broken',
      'session-event:sess-broken:error',
    ]);
  });

  it('rejects with a generic message when the error event carries no text', async () => {
    stub.go.main.SessionBinding.Subscribe.mockResolvedValue([]);
    const listeners = new Map<string, EventCallback>();
    stub.runtime.EventsOn.mockImplementation((topic: string, cb: EventCallback) => {
      listeners.set(topic, cb);
      return () => {};
    });

    const iter = client.orchestrator.subscribeSession({ session_id: 's2', follow: true })[Symbol.asyncIterator]();
    const next = iter.next();
    await new Promise((r) => setTimeout(r, 0));
    listeners.get('session-event:s2:error')?.();

    await expect(next).rejects.toThrow('the session event stream failed');
  });

  it('rejects when the stream fails before SessionBinding.Subscribe returns', async () => {
    const listeners = new Map<string, EventCallback>();
    const unsubscribed: string[] = [];
    stub.runtime.EventsOn.mockImplementation((topic: string, cb: EventCallback) => {
      listeners.set(topic, cb);
      return () => { unsubscribed.push(topic); };
    });
    stub.go.main.SessionBinding.Subscribe.mockImplementation(() => {
      // The Go binding starts forwarding before Subscribe returns, so it can
      // emit the single error event first.
      listeners.get('session-event:sess-early:error')?.({
        session_id: 'sess-early',
        error: 'stream reset at start',
      });
      return Promise.resolve([]);
    });

    const consumed = (async () => {
      try {
        await collectAll(client.orchestrator.subscribeSession({ session_id: 'sess-early', follow: true }));
        return null;
      } catch (err: unknown) {
        return err;
      }
    })();
    const err = await Promise.race([
      consumed,
      new Promise((r) => setTimeout(() => r('timed out'), 200)),
    ]);

    expect(err).toBeInstanceOf(ConnectionError);
    expect((err as Error).message).toContain('stream reset at start');
    expect(unsubscribed.sort()).toEqual([
      'session-event:sess-early',
      'session-event:sess-early:error',
    ]);
  });

  it('rejects with the Subscribe error and unregisters both listeners', async () => {
    const unsubscribed: string[] = [];
    stub.runtime.EventsOn.mockImplementation((topic: string) => {
      return () => { unsubscribed.push(topic); };
    });
    stub.go.main.SessionBinding.Subscribe.mockRejectedValue(new Error('session not found'));

    await expect(
      collectAll(client.orchestrator.subscribeSession({ session_id: 'sess-gone', follow: true })),
    ).rejects.toThrow('session not found');
    expect(unsubscribed.sort()).toEqual([
      'session-event:sess-gone',
      'session-event:sess-gone:error',
    ]);
  });
});

describe('WailsOrchestratorClient.subscribeJobEvents', () => {
  let stub: WailsWindowStub;
  let client: WailsClient;
  let listeners: Map<string, EventCallback>;
  let unsubscribed: string[];

  beforeEach(() => {
    stub = makeWailsStub();
    listeners = new Map();
    unsubscribed = [];
    stub.runtime.EventsOn.mockImplementation((topic: string, cb: EventCallback) => {
      listeners.set(topic, cb);
      return () => { unsubscribed.push(topic); };
    });
    stub.go.main.OrchestratorBinding.SubscribeJobEvents = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(globalThis, 'window', { value: stub, writable: true, configurable: true });
    client = new WailsClient();
  });

  afterEach(() => {
    Object.defineProperty(globalThis, 'window', { value: undefined, writable: true, configurable: true });
    vi.clearAllMocks();
  });

  it('delivers events emitted on the job topic to onEvent', () => {
    const onEvent = vi.fn();
    const onError = vi.fn();
    const cleanup = client.orchestrator.subscribeJobEvents('acme', 'job-1', onEvent, onError);

    listeners.get('job-event:job-1')?.({ job_id: 'job-1', type: 'state', state: 'running' });

    expect(onEvent).toHaveBeenCalledTimes(1);
    expect(onEvent.mock.calls[0][0]).toMatchObject({ job_id: 'job-1', state: 'running' });
    expect(onError).not.toHaveBeenCalled();
    cleanup();
  });

  it('calls onError once and unregisters both listeners on the job error topic', () => {
    const onError = vi.fn();
    client.orchestrator.subscribeJobEvents('acme', 'job-1', vi.fn(), onError);

    const fireError = listeners.get('job-event:job-1:error');
    expect(fireError).toBeDefined();
    fireError?.({ job_id: 'job-1', error: 'stream reset' });
    fireError?.({ job_id: 'job-1', error: 'stream reset' });

    expect(onError).toHaveBeenCalledTimes(1);
    expect(unsubscribed.sort()).toEqual(['job-event:job-1', 'job-event:job-1:error']);
  });

  it('registers both listeners before the binding subscription starts', () => {
    const onError = vi.fn();
    stub.go.main.OrchestratorBinding.SubscribeJobEvents = vi.fn(() => {
      expect(listeners.has('job-event:job-1')).toBe(true);
      expect(listeners.has('job-event:job-1:error')).toBe(true);
      // The Go side can fail the stream before the call returns.
      listeners.get('job-event:job-1:error')?.({ job_id: 'job-1', error: 'immediate' });
      return Promise.resolve();
    });

    client.orchestrator.subscribeJobEvents('acme', 'job-1', vi.fn(), onError);

    expect(stub.go.main.OrchestratorBinding.SubscribeJobEvents).toHaveBeenCalledTimes(1);
    expect(onError).toHaveBeenCalledTimes(1);
  });

  it('calls onError once and unregisters when the binding call rejects', async () => {
    const onError = vi.fn();
    stub.go.main.OrchestratorBinding.SubscribeJobEvents = vi.fn().mockRejectedValue(new Error('not connected'));

    client.orchestrator.subscribeJobEvents('acme', 'job-1', vi.fn(), onError);
    await new Promise((r) => setTimeout(r, 0));

    expect(onError).toHaveBeenCalledTimes(1);
    expect(unsubscribed.sort()).toEqual(['job-event:job-1', 'job-event:job-1:error']);
  });

  it('does not call onError after the caller cleaned up', async () => {
    const onError = vi.fn();
    let rejectSubscribe: (err: Error) => void = () => {};
    stub.go.main.OrchestratorBinding.SubscribeJobEvents = vi.fn(
      () => new Promise<void>((_, reject) => { rejectSubscribe = reject; }),
    );

    const cleanup = client.orchestrator.subscribeJobEvents('acme', 'job-1', vi.fn(), onError);
    const fireError = listeners.get('job-event:job-1:error');
    cleanup();
    fireError?.({ job_id: 'job-1', error: 'late' });
    rejectSubscribe(new Error('late'));
    await new Promise((r) => setTimeout(r, 0));

    expect(onError).not.toHaveBeenCalled();
    expect(unsubscribed.sort()).toEqual(['job-event:job-1', 'job-event:job-1:error']);
  });
});

describe('WailsOrchestratorClient.spawnSession', () => {
  let stub: WailsWindowStub;
  let client: WailsClient;

  beforeEach(() => {
    stub = makeWailsStub();
    Object.defineProperty(globalThis, 'window', {
      value: stub,
      writable: true,
      configurable: true,
    });
    client = new WailsClient();
  });

  afterEach(() => {
    Object.defineProperty(globalThis, 'window', {
      value: undefined,
      writable: true,
      configurable: true,
    });
    vi.clearAllMocks();
  });

  it('calls SessionBinding.Spawn with the full request including SandboxMode and HostAffinity', async () => {
    stub.go.main.SessionBinding.Spawn.mockResolvedValue({
      session_id: 'spawned-1',
      backend: 'claude',
      container_id: 'ctr-abc',
    });

    const resp = await client.orchestrator.spawnSession({
      backend: 'claude',
      model: 'claude-opus-4-5',
      sandbox_mode: 1, // SandboxMode.Required
      host_affinity: 'node-42',
    });

    expect(resp.session_id).toBe('spawned-1');
    expect(stub.go.main.SessionBinding.Spawn).toHaveBeenCalledWith({
      backend: 'claude',
      model: 'claude-opus-4-5',
      sandbox_mode: 1,
      host_affinity: 'node-42',
    });
  });

  it('propagates errors from the Go binding', async () => {
    stub.go.main.SessionBinding.Spawn.mockRejectedValue(new Error('no capacity'));

    await expect(
      client.orchestrator.spawnSession({ backend: 'claude' }),
    ).rejects.toThrow('no capacity');
  });
});

describe('WailsOrchestratorClient.closeSession', () => {
  let stub: WailsWindowStub;
  let client: WailsClient;

  beforeEach(() => {
    stub = makeWailsStub();
    Object.defineProperty(globalThis, 'window', { value: stub, writable: true, configurable: true });
    client = new WailsClient();
  });

  afterEach(() => {
    Object.defineProperty(globalThis, 'window', { value: undefined, writable: true, configurable: true });
    vi.clearAllMocks();
  });

  it('calls SessionBinding.Close and returns the response', async () => {
    stub.go.main.SessionBinding.Close.mockResolvedValue({ session_id: 'close-me', closed: true });

    const resp = await client.orchestrator.closeSession({ session_id: 'close-me' });

    expect(resp.closed).toBe(true);
    expect(stub.go.main.SessionBinding.Close).toHaveBeenCalledWith({ session_id: 'close-me' });
  });
});
