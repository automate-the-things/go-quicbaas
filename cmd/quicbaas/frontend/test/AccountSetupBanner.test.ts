/**
 * AccountSetupBanner — the first-login pointer of row provider-accounts.
 * While a default account of the active tenant awaits its first credential,
 * every page but Accounts names it and links to the setup step.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/svelte';
import type { Account } from '@quicbaas/sdk';

const router = vi.hoisted(() => ({ name: 'dashboard' }));

vi.mock('../src/stores/sdkClient.ts', () => ({
  getSDKClient: vi.fn(),
}));

vi.mock('../src/stores/orchestrator.svelte.ts', () => ({
  orchestratorStore: { activeTenantID: 'default' },
}));

vi.mock('../src/stores/router.svelte.ts', () => ({
  routerStore: router,
  navigateTo: vi.fn(),
}));

import AccountSetupBanner from '../src/components/orchestrator/AccountSetupBanner.svelte';
import { getSDKClient } from '../src/stores/sdkClient.ts';
import { navigateTo } from '../src/stores/router.svelte.ts';

const mockListAccounts = vi.fn();

function account(overrides: Partial<Account> = {}): Account {
  return {
    id: 'acct-1',
    tenant_id: 'default',
    provider: 'claude',
    display_name: 'alice-claude',
    default: false,
    status: 'active',
    refresh_policy: 'static_token',
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides,
  };
}

function withAccounts(accounts: Account[]): void {
  mockListAccounts.mockResolvedValue({ accounts, total: accounts.length });
}

beforeEach(() => {
  vi.clearAllMocks();
  router.name = 'dashboard';
  vi.mocked(getSDKClient).mockResolvedValue({ accounts: { listAccounts: mockListAccounts } } as never);
  withAccounts([]);
});

describe('AccountSetupBanner', () => {
  it('names each account awaiting its credential and links to the setup step', async () => {
    withAccounts([
      account({ id: 'acct-claude', display_name: 'anthropic-default', default: true, status: 'awaiting_credential' }),
      account({ id: 'acct-codex', provider: 'codex', display_name: 'openai-default', default: true, status: 'awaiting_credential' }),
      account({ id: 'acct-live' }),
    ]);
    render(AccountSetupBanner);

    const banner = await screen.findByTestId('account-setup-banner');
    expect(mockListAccounts).toHaveBeenCalledWith({ tenant_id: 'default' });
    expect(banner.textContent).toContain('anthropic-default, openai-default');
    expect(banner.textContent).not.toContain('alice-claude');

    await fireEvent.click(screen.getByRole('button', { name: 'Set up accounts' }));
    expect(navigateTo).toHaveBeenCalledWith('/accounts');
  });

  it('shows nothing once every account has its credential', async () => {
    withAccounts([account()]);
    render(AccountSetupBanner);
    await waitFor(() => expect(mockListAccounts).toHaveBeenCalled());
    expect(screen.queryByTestId('account-setup-banner')).toBeNull();
  });

  it('shows nothing on the Accounts page, which opens on the step itself', async () => {
    router.name = 'accounts';
    withAccounts([account({ status: 'awaiting_credential' })]);
    render(AccountSetupBanner);
    await waitFor(() => expect(mockListAccounts).toHaveBeenCalled());
    expect(screen.queryByTestId('account-setup-banner')).toBeNull();
  });

  it('shows nothing when the listing fails', async () => {
    mockListAccounts.mockRejectedValue(new Error('forbidden'));
    render(AccountSetupBanner);
    await waitFor(() => expect(mockListAccounts).toHaveBeenCalled());
    expect(screen.queryByTestId('account-setup-banner')).toBeNull();
  });
});
