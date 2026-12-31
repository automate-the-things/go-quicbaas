/**
 * ConnectionView.test.ts
 *
 * Verifies that ConnectionView renders its page header and, read-only, the
 * transport and address of the daemon serving the page, lists the
 * browser-stub transports as disabled, and offers no way to switch daemons.
 * Also checks that the 'connection' view is reachable through navigation and
 * the hash router.
 */

import { describe, it, expect, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/svelte';

import ConnectionView from '../src/views/settings/ConnectionView.svelte';
import { setConnected } from '../src/stores/connection.svelte.ts';
import { navigate } from '../src/stores/navigation.svelte.ts';
import { routerStore } from '../src/stores/router.svelte.ts';

beforeEach(() => {
  setConnected(window.location.origin, 'rest');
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

  it('is read-only: no address input, no Apply and no Reset, and shows the page origin', () => {
    const { container } = render(ConnectionView);
    expect(container.querySelector('#connection-address')).toBeNull();
    expect(container.querySelector('input')).toBeNull();
    expect(container.querySelector('form')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Apply' })).toBeNull();
    expect(screen.queryByRole('button', { name: /reset/i })).toBeNull();
    expect(screen.getByTestId('connection-address').textContent).toBe(window.location.origin);
  });

  it('lists grpc-web as a disabled option', () => {
    const { container } = render(ConnectionView);
    const opt = container.querySelector('option[value="grpc-web"]') as HTMLOptionElement;
    expect(opt).not.toBeNull();
    expect(opt.disabled).toBe(true);
    expect(opt.textContent).toContain('not available in the browser yet');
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
