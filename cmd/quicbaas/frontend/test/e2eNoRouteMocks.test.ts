/**
 * e2eNoRouteMocks.test.ts
 *
 * Every `.ts` file under test/e2e (fixtures included) must reach the real
 * daemon, never intercept it: row #2577 requires that no e2e spec mocks the
 * server. This test fails when a file matches MOCK_PATTERN (a Playwright
 * route, fulfill or routeFromHAR call). Observe traffic with
 * `page.on('request')` or `page.waitForRequest` instead.
 *
 * There is no allowlist: test (c) fails if one is reintroduced, so a file
 * that intercepts the server must be converted, not exempted.
 */
import { describe, it, expect } from 'vitest';
import { readFileSync, existsSync, readdirSync, statSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, resolve, join } from 'node:path';

const __filename = fileURLToPath(import.meta.url);
const __dirname = dirname(__filename);

const E2E_DIR = resolve(__dirname, 'e2e');

const MOCK_PATTERN = /\.route\s*\(|\.fulfill\s*\(|\.routeFromHAR\s*\(/;

// Every file under test/e2e reaches the real daemon. Keep this list empty; test (c) fails if an entry is added.
const ALLOWLIST: string[] = [];

function e2eFiles(): string[] {
  const out: string[] = [];
  const walk = (dir: string, prefix: string): void => {
    for (const name of readdirSync(dir).sort()) {
      if (name === 'node_modules') continue;
      const abs = join(dir, name);
      const rel = prefix ? `${prefix}/${name}` : name;
      if (statSync(abs).isDirectory()) {
        walk(abs, rel);
      } else if (name.endsWith('.ts')) {
        out.push(rel);
      }
    }
  };
  walk(E2E_DIR, '');
  return out;
}

function mockLines(rel: string): number[] {
  const lines = readFileSync(resolve(E2E_DIR, rel), 'utf8').split('\n');
  const hits: number[] = [];
  lines.forEach((line, i) => {
    if (MOCK_PATTERN.test(line)) hits.push(i + 1);
  });
  return hits;
}

describe('e2e specs reach the real daemon (no route mocks)', () => {
  it('(a) the walk finds the e2e specs', () => {
    expect(e2eFiles().filter((f) => f.endsWith('.spec.ts')).length).toBeGreaterThanOrEqual(30);
  });

  it.each(e2eFiles().filter((f) => !ALLOWLIST.includes(f)))(
    '(b) %s does not intercept the server',
    (f) => {
      const lines = mockLines(f);
      expect(lines, `${f} lines ${lines.join(', ')} match ${MOCK_PATTERN}`).toEqual([]);
    },
  );

  it('(c) the allowlist is empty', () => {
    for (const f of ALLOWLIST) {
      expect(existsSync(resolve(E2E_DIR, f)), `${f} is on the allowlist but does not exist`).toBe(true);
      expect(
        mockLines(f).length,
        `${f} no longer mocks the server: remove it from the allowlist`,
      ).toBeGreaterThan(0);
    }
    expect(ALLOWLIST, 'no file under test/e2e may mock the server').toEqual([]);
  });
});
