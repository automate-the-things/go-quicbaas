/**
 * E2E coverage matrix completeness.
 *
 * test/e2e/README.md holds a coverage matrix between the
 * `<!-- coverage-matrix:start -->` and `<!-- coverage-matrix:end -->`
 * markers: one row per route name of the `RouteName` type in
 * src/stores/router.svelte.ts. Each matrix line starts with "| `"; the
 * first cell is the route name in backticks, the last cell lists the
 * covering spec files, each in backticks and separated by ", ", or the
 * single word `none`. No cell contains a `|`.
 *
 * This test fails when a route name has no row, when a row names something
 * that is not a route name (a stale or alias row), when a route has two
 * rows, or when a row names a spec file that does not exist in test/e2e.
 *
 * The router module is read as text, never imported: importing it installs
 * a window `hashchange` listener.
 */
import { describe, it, expect } from 'vitest';
import { readFileSync, existsSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, resolve } from 'node:path';

const __filename = fileURLToPath(import.meta.url);
const __dirname = dirname(__filename);

const ROUTE_MARKER = 'export type RouteName =';
const MATRIX_START = '<!-- coverage-matrix:start -->';
const MATRIX_END = '<!-- coverage-matrix:end -->';

function routeNames(): string[] {
  const src = readFileSync(resolve(__dirname, '..', 'src/stores/router.svelte.ts'), 'utf8');
  const start = src.indexOf(ROUTE_MARKER);
  if (start < 0) {
    throw new Error(`router.svelte.ts: marker "${ROUTE_MARKER}" not found`);
  }
  const end = src.indexOf(';', start);
  if (end < 0) {
    throw new Error('router.svelte.ts: no ";" after the RouteName type');
  }
  const block = src.slice(start + ROUTE_MARKER.length, end);
  return [...block.matchAll(/'([a-z][a-z0-9-]*)'/g)].map((m) => m[1]);
}

interface MatrixRow {
  route: string;
  specsCell: string;
  specs: string[];
}

function matrixRows(): MatrixRow[] {
  const text = readFileSync(resolve(__dirname, 'e2e', 'README.md'), 'utf8');
  const start = text.indexOf(MATRIX_START);
  if (start < 0) throw new Error(`test/e2e/README.md: marker ${MATRIX_START} not found`);
  const end = text.indexOf(MATRIX_END, start);
  if (end < 0) throw new Error(`test/e2e/README.md: marker ${MATRIX_END} not found`);
  const body = text.slice(start + MATRIX_START.length, end);
  return body
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line.startsWith('| `'))
    .map((line) => {
      const cells = line.split('|').slice(1, -1).map((c) => c.trim());
      const route = cells[0].replace(/`/g, '');
      const specsCell = cells[cells.length - 1];
      const specs = [...specsCell.matchAll(/`([A-Za-z0-9_.-]+\.spec\.ts)`/g)].map((m) => m[1]);
      return { route, specsCell, specs };
    });
}

describe('E2E coverage matrix (test/e2e/README.md)', () => {
  it('parses the router RouteName type into a list of unique names', () => {
    const names = routeNames();
    expect(names.length).toBeGreaterThanOrEqual(40);
    expect(new Set(names).size).toBe(names.length);
  });

  it.each(routeNames())('route %s has a matrix row', (name) => {
    const rows = matrixRows().filter((r) => r.route === name);
    expect(rows.length, `route "${name}" needs exactly one row in test/e2e/README.md`).toBe(1);
  });

  it('every row names a router route and no route appears twice', () => {
    const names = new Set(routeNames());
    const seen = new Set<string>();
    for (const row of matrixRows()) {
      expect(names.has(row.route), `row "${row.route}" is not a RouteName in router.svelte.ts`).toBe(true);
      expect(seen.has(row.route), `route "${row.route}" has more than one row`).toBe(false);
      seen.add(row.route);
    }
  });

  it('every row names existing spec files (or exactly none)', () => {
    for (const row of matrixRows()) {
      if (row.specsCell === 'none') continue;
      expect(row.specs.length, `row "${row.route}" names no spec file and is not "none"`).toBeGreaterThan(0);
      for (const spec of row.specs) {
        expect(
          existsSync(resolve(__dirname, 'e2e', spec)),
          `row "${row.route}" names ${spec}, which does not exist in test/e2e`,
        ).toBe(true);
      }
    }
  });
});
