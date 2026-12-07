/**
 * AgentsViewTenantSwitch.test.ts
 *
 * The Agents page's agent and pool dialogs stay bound to the tenant they
 * opened under: a get reply that lands after a tenant switch opens no
 * dialog, a tenant switch closes an open dialog, and a save whose tenant is
 * no longer active writes nothing.
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';
import type { Agent, AgentPool } from '@quicbaas/sdk';
import { reactiveTenantStore, gate, settle } from './tenantSwitch.svelte.ts';

vi.mock('../src/stores/sdkClient.ts', () => ({ getSDKClient: vi.fn() }));
vi.mock('../src/stores/orchestrator.svelte.ts', async () => {
  const { reactiveTenantStore } = await import('./tenantSwitch.svelte.ts');
  return { orchestratorStore: reactiveTenantStore };
});
vi.mock('../src/stores/toast.svelte.ts', () => ({ showToast: vi.fn() }));

import AgentsView from '../src/views/orchestrator/AgentsView.svelte';
import { getSDKClient } from '../src/stores/sdkClient.ts';

const api = {
  listAgents: vi.fn(),
  getAgent: vi.fn(),
  createAgent: vi.fn(),
  updateAgent: vi.fn(),
  deleteAgent: vi.fn(),
  agentUsedBy: vi.fn(),
  listPools: vi.fn(),
  getPool: vi.fn(),
  createPool: vi.fn(),
  updatePool: vi.fn(),
  deletePool: vi.fn(),
  poolUsedBy: vi.fn(),
};

const coder: Agent = {
  id: 'coder',
  name: 'Coder',
  roles: ['coding'],
  backend: 'claude',
  model: 'opus',
  updated_at: '2026-01-01T00:00:00Z',
};

const mainPool: AgentPool = {
  id: 'main-pool',
  name: 'Main pool',
  agents: ['coder'],
  updated_at: '2026-01-01T00:00:00Z',
};

function client(): never {
  return { agents: api } as never;
}

function button(text: string): HTMLButtonElement {
  const found = Array.from(document.querySelectorAll('button')).find((b) => b.textContent?.trim() === text);
  if (!found) throw new Error(`no button ${text}`);
  return found as HTMLButtonElement;
}

function dialogField(id: string): HTMLElement | null {
  return document.getElementById(id);
}

beforeEach(() => {
  vi.clearAllMocks();
  reactiveTenantStore.activeTenantID = 'acme';
  api.listAgents.mockResolvedValue([coder]);
  api.listPools.mockResolvedValue([mainPool]);
  api.getAgent.mockResolvedValue(coder);
  api.getPool.mockResolvedValue(mainPool);
  api.createAgent.mockImplementation(async (a: Agent) => a);
  api.updateAgent.mockImplementation(async (_id: string, a: Agent) => a);
  api.createPool.mockImplementation(async (p: AgentPool) => p);
  api.updatePool.mockImplementation(async (_id: string, p: AgentPool) => p);
  vi.mocked(getSDKClient).mockResolvedValue(client());
});

describe('AgentsView — agent dialog and tenant switch', () => {
  it('drops a getAgent reply that lands after a tenant switch', async () => {
    const reply = gate<Agent>();
    api.getAgent.mockReturnValueOnce(reply.promise);
    render(AgentsView);
    await fireEvent.click(await screen.findByRole('button', { name: 'Edit agent coder' }));
    expect(api.getAgent).toHaveBeenCalledWith('coder', 'acme');

    reactiveTenantStore.activeTenantID = 'other';
    await settle();
    reply.open(coder);
    await settle();
    expect(dialogField('agent-name')).toBeNull();
  });

  it('closes an open edit dialog on a tenant switch', async () => {
    render(AgentsView);
    await fireEvent.click(await screen.findByRole('button', { name: 'Edit agent coder' }));
    await settle();
    expect(dialogField('agent-name')).not.toBeNull();

    reactiveTenantStore.activeTenantID = 'other';
    await settle();
    expect(dialogField('agent-name')).toBeNull();
  });

  it('closes an open create dialog on a tenant switch', async () => {
    render(AgentsView);
    await screen.findByText('Coder');
    await fireEvent.click(screen.getByRole('button', { name: 'New agent' }));
    expect(dialogField('agent-id')).not.toBeNull();

    reactiveTenantStore.activeTenantID = 'other';
    await settle();
    expect(dialogField('agent-id')).toBeNull();
  });

  it('saves to the tenant the dialog opened under, and refuses once that tenant is left', async () => {
    render(AgentsView);
    await fireEvent.click(await screen.findByRole('button', { name: 'Edit agent coder' }));
    await settle();

    const held = gate<never>();
    vi.mocked(getSDKClient).mockReturnValueOnce(held.promise as never);
    await fireEvent.click(button('Save'));
    reactiveTenantStore.activeTenantID = 'other';
    held.open(client());
    await settle();
    expect(api.updateAgent).not.toHaveBeenCalled();
    expect(api.createAgent).not.toHaveBeenCalled();
  });

  it('saves an edit with the dialog tenant while it is active', async () => {
    render(AgentsView);
    await fireEvent.click(await screen.findByRole('button', { name: 'Edit agent coder' }));
    await settle();
    await fireEvent.click(button('Save'));
    await settle();
    expect(api.updateAgent).toHaveBeenCalledWith('coder', expect.objectContaining({ id: 'coder' }), 'acme');
  });
});

describe('AgentsView — pool dialog and tenant switch', () => {
  it('drops a getPool reply that lands after a tenant switch', async () => {
    const reply = gate<AgentPool>();
    api.getPool.mockReturnValueOnce(reply.promise);
    render(AgentsView);
    await fireEvent.click(await screen.findByRole('button', { name: 'Edit pool main-pool' }));
    expect(api.getPool).toHaveBeenCalledWith('main-pool', 'acme');

    reactiveTenantStore.activeTenantID = 'other';
    await settle();
    reply.open(mainPool);
    await settle();
    expect(dialogField('pool-name')).toBeNull();
  });

  it('closes an open edit dialog on a tenant switch', async () => {
    render(AgentsView);
    await fireEvent.click(await screen.findByRole('button', { name: 'Edit pool main-pool' }));
    await settle();
    expect(dialogField('pool-name')).not.toBeNull();

    reactiveTenantStore.activeTenantID = 'other';
    await settle();
    expect(dialogField('pool-name')).toBeNull();
  });

  it('saves to the tenant the dialog opened under, and refuses once that tenant is left', async () => {
    render(AgentsView);
    await fireEvent.click(await screen.findByRole('button', { name: 'Edit pool main-pool' }));
    await settle();

    const held = gate<never>();
    vi.mocked(getSDKClient).mockReturnValueOnce(held.promise as never);
    await fireEvent.click(button('Save'));
    reactiveTenantStore.activeTenantID = 'other';
    held.open(client());
    await settle();
    expect(api.updatePool).not.toHaveBeenCalled();
    expect(api.createPool).not.toHaveBeenCalled();
  });

  it('saves an edit with the dialog tenant while it is active', async () => {
    render(AgentsView);
    await fireEvent.click(await screen.findByRole('button', { name: 'Edit pool main-pool' }));
    await settle();
    await fireEvent.click(button('Save'));
    await settle();
    expect(api.updatePool).toHaveBeenCalledWith('main-pool', expect.objectContaining({ id: 'main-pool' }), 'acme');
  });
});
