/**
 * daemonAddress.test.ts: parsing of the address the Connection view
 * switches to (#2581).
 */

import { describe, it, expect } from 'vitest';
import { parseDaemonAddress, daemonUIURL } from '../src/lib/daemonAddress.ts';

describe('parseDaemonAddress', () => {
  it.each([
    ['https://node.example:8443', 'https://node.example:8443'],
    ['http://127.0.0.1:18080/', 'http://127.0.0.1:18080'],
    ['  https://node.example/ui/  ', 'https://node.example'],
    ['https://node.example/ui', 'https://node.example'],
    ['node.example:8443', 'https://node.example:8443'],
    ['HTTPS://Node.Example:443', 'https://node.example'],
  ])('accepts %s as %s', (input, origin) => {
    expect(parseDaemonAddress(input)).toEqual({ ok: true, origin });
  });

  it.each([
    ['', /Enter the daemon address/],
    ['   ', /Enter the daemon address/],
    ['ftp://node.example', /Only http and https/],
    ['javascript://alert(1)', /Only http and https/],
    ['https://user:pw@node.example', /credentials/],
    ['https://node.example/?a=1', /query or fragment/],
    ['https://node.example/#/x', /query or fragment/],
    ['https://node.example/api/v1', /without a path/],
    ['https://exa mple', /Not a valid address/],
  ])('refuses %j', (input, msg) => {
    const r = parseDaemonAddress(input);
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.error).toMatch(msg);
  });
});

describe('daemonUIURL', () => {
  it('points at the Connection view of the daemon UI', () => {
    expect(daemonUIURL('https://node.example:8443')).toBe('https://node.example:8443/ui/#/connection');
  });
});
