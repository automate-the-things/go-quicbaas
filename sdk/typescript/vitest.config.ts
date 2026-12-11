import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    // Use the test tsconfig so test files and src files share the same
    // compiler settings without overriding rootDir in the library tsconfig.
    typecheck: {
      // src plus the type-level tests (*.test-d.ts): `vitest run --typecheck`
      // (make test-sdk-ts) type-checks these, and an error in src fails it.
      tsconfig: './tsconfig.typecheck.json',
    },
    environment: 'node',
  },
});
