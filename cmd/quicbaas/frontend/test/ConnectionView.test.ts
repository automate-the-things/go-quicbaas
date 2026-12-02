/**
 * ConnectionView.test.ts
 *
 * Verifies that ConnectionView renders its page header and the current
 * transport and address (the page's own daemon), that it offers no way to
 * change them, and that an address left in browser storage by an earlier
 * build does not change what it shows. Also checks that the 'connection'
 * view is reachable through navigation and the hash router.
 */

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/svelte';

vi.mock('../src/stores/toast.svelte.ts', () => ({
  showToast: vi.fn(),
}));

import ConnectionView from '../src/views/settings/ConnectionView.svelte';
import { setConnected } from '../src/stores/connection.svelte.ts';
import { navigate } from '../src/stores/navigation.svelte.ts';
import { routerStore } from '../src/stores/router.svelte.ts';

beforeEach(() => {
  vi.clearAllMocks();
  window.localStorage.clear();
  setConnected(window.location.origin, 'rest');
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.localStorage.clear();
});

describe('ConnectionView', () => {
  it('renders the page heading with icon', () => {
    const { container } = render(ConnectionView);
    const h1 = container.querySelector('h1');
    expect(h1).not.toBeNull();
    expect(h1!.textContent).toContain('Connection');
    expect(container.querySelector('header.page-header svg')).not.toBeNull();
  });

  it('shows the current transport and address', () => {
    render(ConnectionView);
    expect(screen.getByTestId('connection-transport').textContent).toBe('rest');
    expect(screen.getByTestId('connection-address').textContent).toBe(window.location.origin);
  });

  it('offers no way to change the transport or address', () => {
    const { container } = render(ConnectionView);
    expect(container.querySelector('#connection-address')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Apply' })).toBeNull();
    expect(screen.queryByRole('combobox')).toBeNull();
  });

  it('shows the page origin even with an address left in browser storage', () => {
    window.localStorage.setItem(
      'quicbaas.connection.v1',
      JSON.stringify({ transport: 'rest', baseURL: 'https://other.example:8443' }),
    );
    render(ConnectionView);
    expect(screen.getByTestId('connection-address').textContent).toBe(window.location.origin);
  });
});

describe('connection routing', () => {
  it('navigate("connection") sets the hash to #/connection', () => {
    window.location.hash = '#/dashboard';
    navigate('connection');
    expect(window.location.hash).toBe('#/connection');
  });

  it('the router maps #/connection to the connection route', async () => {
    window.location.hash = '#/connection';
    window.dispatchEvent(new HashChangeEvent('hashchange'));
    await waitFor(() => expect(routerStore.name).toBe('connection'));
  });
});
