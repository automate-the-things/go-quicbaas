/**
 * ConnectionView.test.ts
 *
 * Verifies that ConnectionView renders its page header, the transport and
 * address of the daemon serving the page, lists the browser-stub transports
 * as disabled, and lets the user switch to another daemon: a valid address
 * loads that daemon's UI, an invalid one shows why, and the page's own
 * address is a no-op. Also checks that the 'connection' view is reachable
 * through navigation and the hash router.
 */

import { describe, it, expect, beforeEach } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/svelte';
import { vi } from 'vitest';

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

  it('prefills the address input with the page origin', () => {
    const { container } = render(ConnectionView);
    const input = container.querySelector('#connection-address') as HTMLInputElement;
    expect(input).not.toBeNull();
    expect(input.value).toBe(window.location.origin);
    expect((container.querySelector('#connection-transport') as HTMLSelectElement).disabled).toBe(false);
  });

  it('switching to another daemon loads that daemon\'s UI', async () => {
    const navigateTo = vi.fn();
    const { container } = render(ConnectionView, { props: { navigateTo } });
    const input = container.querySelector('#connection-address') as HTMLInputElement;
    await fireEvent.input(input, { target: { value: 'https://other.example:8443/' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Switch' }));
    expect(navigateTo).toHaveBeenCalledWith('https://other.example:8443/ui/#/connection');
    expect(screen.queryByTestId('connection-error')).toBeNull();
  });

  it('an invalid address shows why and does not navigate', async () => {
    const navigateTo = vi.fn();
    const { container } = render(ConnectionView, { props: { navigateTo } });
    const input = container.querySelector('#connection-address') as HTMLInputElement;
    await fireEvent.input(input, { target: { value: 'ftp://other.example' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Switch' }));
    expect(navigateTo).not.toHaveBeenCalled();
    expect(screen.getByTestId('connection-error').textContent).toContain('Only http and https');
    expect(input.getAttribute('aria-invalid')).toBe('true');
  });

  it('the page\'s own address is a no-op with a notice, and Reset restores it', async () => {
    const navigateTo = vi.fn();
    const { container } = render(ConnectionView, { props: { navigateTo } });
    const input = container.querySelector('#connection-address') as HTMLInputElement;
    await fireEvent.click(screen.getByRole('button', { name: 'Switch' }));
    expect(navigateTo).not.toHaveBeenCalled();
    expect(screen.getByTestId('connection-notice').textContent).toContain('already connected');

    await fireEvent.input(input, { target: { value: 'nonsense value' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Reset' }));
    expect(input.value).toBe(window.location.origin);
    expect(screen.queryByTestId('connection-notice')).toBeNull();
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
