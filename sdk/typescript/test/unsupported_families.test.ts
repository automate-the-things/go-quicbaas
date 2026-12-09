// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// gRPC-Web, Unix and Wails cannot carry projects, sdlc, accounts or prompts today (see
// docs/software-factory/api.md for why). Each family is still an object of
// its declared type whose every verb rejects — not a null that fails with
// "cannot read properties of null" far from the cause. projects, sdlc and
// accounts reject with TransportNotSupportedError, naming the transport, the
// family, the verb and the reason, on gRPC-Web, Unix and Wails. Prompts do the
// same on Unix and Wails, but reject with GrpcWebNotImplementedError on
// gRPC-Web, as docs/SPEC.md (multiprotocol-api) requires.

import { describe, it, expect } from 'vitest';
import { GrpcWebClient, GrpcWebNotImplementedError } from '../src/grpc_web';
import { UnixClient } from '../src/unix';
import { QuicClient } from '../src/quic.js';
import { McpClient } from '../src/mcp.js';
import { WailsClient } from '../src/wails';
import { RestClient } from '../src/rest';
import { TransportNotSupportedError } from '../src/errors';
import { unsupportedClient } from '../src/unsupported';
import type { Client } from '../src/interfaces';
import type { ProjectsClient } from '../src/projects';

const transports: Array<{ name: string; client: () => Client; reason: string }> = [
  { name: 'grpc-web', client: () => new GrpcWebClient('http://node.example'), reason: 'no gRPC-Web endpoint' },
  { name: 'unix', client: () => new UnixClient('/run/quicbaas.sock'), reason: 'no Node gRPC client' },
  { name: 'wails', client: () => new WailsClient(), reason: 'no Wails binding' },
];

describe.each(transports)('$name transport — projects, sdlc and accounts (and prompts on unix and wails)', ({ name, client, reason }) => {
  it('rejects every family verb with the transport, family, verb and reason', async () => {
    const c = client();
    const calls: Array<[string, string, Promise<unknown>]> = [
      ['projects', 'createProject', c.projects.createProject({ tenant_id: 'tenant-a', name: 'api' })],
      ['sdlc', 'binding', c.sdlc.binding('tenant-a', 'proj-1')],
      ['accounts', 'listAccountsPage', c.accounts.listAccountsPage({ tenant_id: 'tenant-a' })],
    ];
    if (name !== 'grpc-web') {
      calls.push(['prompts', 'getEffectivePrompt', c.prompts.getEffectivePrompt({ set: 'sdlc', name: 'plan' })]);
    }

    for (const [family, method, call] of calls) {
      const err = await call.catch((e: unknown) => e);
      expect(err).toBeInstanceOf(TransportNotSupportedError);
      const refusal = err as TransportNotSupportedError;
      expect(refusal.transport).toBe(name);
      expect(refusal.family).toBe(family);
      expect(refusal.method).toBe(method);
      expect(refusal.reason).toContain(reason);
      expect(refusal.message).toBe(`${name} transport does not carry ${family}.${method}: ${refusal.reason}`);
    }
  });

  it('is not mistaken for a promise when awaited', async () => {
    const c = client();
    const projects = await Promise.resolve(c.projects);
    expect(projects).toBe(c.projects);
  });
});

// The families the desktop app has no Wails binding for. Each pair names a
// real verb of the family's interface. The type keeps the pair honest under
// `tsc -p tsconfig.test.json`; the REST-client check below keeps it honest
// under `vitest run`, which does not typecheck.
type Verb<F extends keyof Client> = Extract<keyof Client[F], string>;
const wailsUnbound = <F extends keyof Client>(family: F, method: Verb<F>): [string, string] => [family, method];

const wailsUnboundFamilies: Array<[string, string]> = [
  wailsUnbound('data', 'kvList'),
  wailsUnbound('vectors', 'listNamespaces'),
  wailsUnbound('timeseries', 'listMetrics'),
  wailsUnbound('objects', 'listObjects'),
  wailsUnbound('rag', 'query'),
  wailsUnbound('embeddings', 'listProviders'),
  wailsUnbound('messaging', 'listChannels'),
  wailsUnbound('scheduler', 'listJobs'),
  wailsUnbound('agents', 'listAgents'),
  wailsUnbound('iam', 'listTenants'),
  wailsUnbound('kms', 'listKeys'),
  wailsUnbound('secrets', 'listSecrets'),
  wailsUnbound('ca', 'caInfo'),
  wailsUnbound('trust', 'crossSignedRootPool'),
  wailsUnbound('crypto', 'hash'),
  wailsUnbound('dek', 'listDEKs'),
  wailsUnbound('dynamicSecrets', 'listRoles'),
  wailsUnbound('barrier', 'status'),
  wailsUnbound('tenantBarrier', 'tenantBarrierStatus'),
  wailsUnbound('ceremony', 'claimCertComplete'),
  wailsUnbound('cluster', 'status'),
  wailsUnbound('seal', 'status'),
  wailsUnbound('entities', 'list'),
  wailsUnbound('attestation', 'listEndorsements'),
  wailsUnbound('xkmsKeys', 'listKeys'),
  wailsUnbound('piv', 'listSlots'),
  wailsUnbound('xkms', 'listBackends'),
  wailsUnbound('clusterNodes', 'listNodes'),
  wailsUnbound('kmsAdmin', 'getKeyMetadata'),
  wailsUnbound('objectStorageAdmin', 'storageStats'),
  wailsUnbound('parameters', 'list'),
  wailsUnbound('vectorAdmin', 'getGlobalStats'),
  wailsUnbound('xkmsFido2', 'beginAddCredential'),
  wailsUnbound('registry', 'resolve'),
  wailsUnbound('cache', 'stats'),
];

describe('wails transport — families without a binding', () => {
  it('lists only verbs the family actually has', () => {
    const rest = new RestClient('http://node.example') as unknown as Record<string, Record<string, unknown>>;
    for (const [family, method] of wailsUnboundFamilies) {
      expect.soft(typeof rest[family][method], `${family}.${method}`).toBe('function');
    }
  });

  it.each(wailsUnboundFamilies)('%s.%s rejects with TransportNotSupportedError', async (family, method) => {
    const c = new WailsClient() as unknown as Record<string, Record<string, () => Promise<unknown>>>;
    const err = await c[family][method]().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(TransportNotSupportedError);
    const refusal = err as TransportNotSupportedError;
    expect(refusal.transport).toBe('wails');
    expect(refusal.family).toBe(family);
    expect(refusal.method).toBe(method);
    expect(refusal.reason).toContain('no Wails binding');
  });

  it('is not mistaken for a promise when awaited', async () => {
    const c = new WailsClient();
    const kms = await Promise.resolve(c.kms);
    expect(kms).toBe(c.kms);
  });
});

// nonRestFamilies is every flat family a non-REST transport refuses: the
// Wails list plus sshKeys. ssh's knownHosts and authorized sub-clients are
// checked on their own (sshSubclients), since ssh itself is a plain object.
const nonRestFamilies: Array<[string, string]> = [...wailsUnboundFamilies, wailsUnbound('sshKeys', 'list')];
// barrier and ceremony are real over QUIC, MCP and gRPC-Web.
const realOffRest = new Set(['barrier', 'ceremony']);
const withoutRealFamilies = nonRestFamilies.filter(([family]) => !realOffRest.has(family));
const sshSubclients: Array<[string, string]> = [
  ['knownHosts', 'list'],
  ['authorized', 'emit'],
];
type Verbs = Record<string, Record<string, () => Promise<unknown>>>;

describe('non-REST family lists', () => {
  it('lists only verbs the families actually have', () => {
    const rest = new RestClient('http://node.example') as unknown as Verbs;
    for (const [family, method] of nonRestFamilies) {
      expect.soft(typeof rest[family][method], `${family}.${method}`).toBe('function');
    }
    const ssh = (rest as unknown as Record<string, Verbs>).ssh;
    for (const [sub, method] of sshSubclients) {
      expect.soft(typeof ssh[sub][method], `ssh.${sub}.${method}`).toBe('function');
    }
  });
});

describe.each([
  { name: 'quic', client: (): Client => new QuicClient('https://node.example'), families: withoutRealFamilies },
  { name: 'unix', client: (): Client => new UnixClient('/run/quicbaas.sock'), families: nonRestFamilies },
  { name: 'mcp', client: (): Client => new McpClient('http://node.example/mcp'), families: withoutRealFamilies },
])('$name transport — families it does not carry', ({ name, client, families }) => {
  it.each(families)('%s.%s rejects with TransportNotSupportedError', async (family, method) => {
    const c = client() as unknown as Verbs;
    const err = await c[family][method]().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(TransportNotSupportedError);
    const refusal = err as TransportNotSupportedError;
    expect(refusal.transport).toBe(name);
    expect(refusal.family).toBe(family);
    expect(refusal.method).toBe(method);
    expect(refusal.reason).toContain('rest transport');
  });

  it.each(sshSubclients)('ssh.%s.%s rejects with TransportNotSupportedError', async (sub, method) => {
    const ssh = client().ssh as unknown as Verbs;
    const err = await ssh[sub][method]().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(TransportNotSupportedError);
    const refusal = err as TransportNotSupportedError;
    expect(refusal.transport).toBe(name);
    expect(refusal.family).toBe(`ssh.${sub}`);
    expect(refusal.method).toBe(method);
    expect(refusal.reason).toContain('rest transport');
  });

  it('ssh.keys is sshKeys', () => {
    const c = client();
    expect(c.ssh.keys).toBe(c.sshKeys);
  });

  it('is not mistaken for a promise when awaited', async () => {
    const c = client();
    expect(await Promise.resolve(c.kms)).toBe(c.kms);
  });
});

describe('gRPC-Web — families it does not carry', () => {
  const client = (): Client => new GrpcWebClient('http://node.example');

  it.each(withoutRealFamilies)('%s.%s rejects with GrpcWebNotImplementedError', async (family, method) => {
    const c = client() as unknown as Verbs;
    const err = await c[family][method]().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(GrpcWebNotImplementedError);
    expect(err).not.toBeInstanceOf(TransportNotSupportedError);
    expect((err as GrpcWebNotImplementedError).message).toContain(`${family}.${method}`);
  });

  it.each(sshSubclients)('ssh.%s.%s rejects with GrpcWebNotImplementedError', async (sub, method) => {
    const ssh = client().ssh as unknown as Verbs;
    const err = await ssh[sub][method]().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(GrpcWebNotImplementedError);
    expect(err).not.toBeInstanceOf(TransportNotSupportedError);
    expect((err as GrpcWebNotImplementedError).message).toContain(`ssh.${sub}.${method}`);
  });

  it('ssh.keys is sshKeys', () => {
    const c = client();
    expect(c.ssh.keys).toBe(c.sshKeys);
  });

  it('is not mistaken for a promise when awaited', async () => {
    const c = client();
    expect(await Promise.resolve(c.kms)).toBe(c.kms);
  });
});

describe('unsupportedClient', () => {
  it('names the verb that was called', async () => {
    const projects = unsupportedClient<ProjectsClient>('test', 'projects', 'because');
    const err = await projects.deleteProject('tenant-a', 'proj-1').catch((e: unknown) => e);
    expect((err as TransportNotSupportedError).method).toBe('deleteProject');
    expect((err as TransportNotSupportedError).message).toBe('test transport does not carry projects.deleteProject: because');
  });

  it('answers nothing for symbol lookups, so inspection does not throw', () => {
    const projects = unsupportedClient<ProjectsClient>('test', 'projects', 'because');
    expect((projects as unknown as Record<symbol, unknown>)[Symbol.iterator]).toBeUndefined();
    expect(String(Object.keys(projects))).toBe('');
  });
});

describe('gRPC-Web prompts', () => {
  it('gRPC-Web prompts reject every verb with GrpcWebNotImplementedError', async () => {
    const p = new GrpcWebClient('http://node.example').prompts;
    const addr = { set: 'sdlc', name: 'plan' };
    const calls: Array<[string, () => Promise<unknown>]> = [
      ['listPrompts', () => p.listPrompts({ set: 'sdlc' })],
      ['getPrompt', () => p.getPrompt(addr)],
      ['getEffectivePrompt', () => p.getEffectivePrompt(addr)],
      ['diffPrompt', () => p.diffPrompt(addr)],
      ['getPromptHistory', () => p.getPromptHistory(addr)],
      ['putPrompt', () => p.putPrompt({ ...addr, content: 'x', note: 'n', expected_version: 1 })],
      ['rollbackPrompt', () => p.rollbackPrompt({ ...addr, to_version: 1, expected_version: 2 })],
      ['resetPrompt', () => p.resetPrompt({ ...addr, expected_version: 1 })],
    ];

    for (const [verb, call] of calls) {
      const err = await call().catch((e: unknown) => e);
      expect(err).toBeInstanceOf(GrpcWebNotImplementedError);
      expect(err).not.toBeInstanceOf(TransportNotSupportedError);
      expect((err as GrpcWebNotImplementedError).message).toContain(`prompts.${verb}`);
    }
  });

  it('is not mistaken for a promise when awaited', async () => {
    const p = new GrpcWebClient('http://node.example').prompts;
    expect(await Promise.resolve(p)).toBe(p);
    expect((p as unknown as Record<symbol, unknown>)[Symbol.iterator]).toBeUndefined();
  });
});
