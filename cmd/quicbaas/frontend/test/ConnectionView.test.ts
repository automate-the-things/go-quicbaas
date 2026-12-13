/**
 * ConnectionView.test.ts
 *
 * Exercises browser and desktop connection settings and their hash route.
 */

import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/svelte';

import ConnectionView from '../src/views/settings/ConnectionView.svelte';
import { resetSDKClient } from '../src/stores/sdkClient.ts';
import { setConnected, setDisconnected } from '../src/stores/connection.svelte.ts';
import { navigate } from '../src/stores/navigation.svelte.ts';
import { routerStore } from '../src/stores/router.svelte.ts';

beforeEach(() => {
  setConnected(window.location.origin, 'rest');
});

afterEach(() => {
  vi.unstubAllGlobals();
  resetSDKClient();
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

  it('validates a browser address before switching', async () => {
    render(ConnectionView);
    const address = screen.getByRole('textbox', { name: 'Daemon address' });
    await fireEvent.input(address, { target: { value: 'https://user:secret@daemon.example/' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Apply' }));
    expect(screen.getByRole('alert')).toHaveTextContent(/HTTP or HTTPS origin/);
    expect(screen.getByTestId('connection-address')).toHaveTextContent(window.location.origin);
  });

  it('changes the desktop daemon address and transport through Wails', async () => {
    const connect = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal('go', { main: { ConnectionBinding: { Connect: connect } } });
    resetSDKClient();
    setDisconnected();

    render(ConnectionView);
    await fireEvent.change(screen.getByRole('combobox', { name: 'Transport' }), {
      target: { value: 'grpc' },
    });
    await fireEvent.input(screen.getByRole('textbox', { name: 'Daemon address' }), {
      target: { value: 'daemon.example:9443' },
    });
    await fireEvent.click(screen.getByRole('button', { name: 'Apply' }));

    await waitFor(() => expect(screen.getByTestId('connection-transport')).toHaveTextContent('grpc'));
    expect(screen.getByTestId('connection-address')).toHaveTextContent('daemon.example:9443');
    expect(connect).toHaveBeenCalledWith('daemon.example:9443', 'grpc', '');

    await fireEvent.change(screen.getByRole('combobox', { name: 'Transport' }), {
      target: { value: 'rest' },
    });
    await fireEvent.input(screen.getByRole('textbox', { name: 'Daemon address' }), {
      target: { value: 'https://other-daemon.example:9443' },
    });
    await fireEvent.click(screen.getByRole('button', { name: 'Apply' }));

    await waitFor(() => expect(screen.getByTestId('connection-transport')).toHaveTextContent('rest'));
    expect(screen.getByTestId('connection-address')).toHaveTextContent('https://other-daemon.example:9443');
    expect(connect).toHaveBeenLastCalledWith('https://other-daemon.example:9443', 'rest', '');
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
