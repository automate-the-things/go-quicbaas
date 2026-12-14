/**
 * connection.test.ts
 *
 * Verifies that activeConnection() in stores/sdkClient.ts reports REST to the
 * daemon that serves the page.
 */

import { describe, it, expect } from 'vitest';
import { activeConnection } from '../src/stores/sdkClient.ts';

describe('activeConnection', () => {
  it('reports the page origin', () => {
    expect(activeConnection()).toEqual({
      transport: 'rest',
      address: window.location.origin,
    });
  });
});
