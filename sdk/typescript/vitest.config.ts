import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    // Type-check with tsconfig.typecheck.json, which extends the library
    // tsconfig and sets its own rootDir, so the library tsconfig keeps rootDir src.
    typecheck: {
      // src plus the type-level tests (*.test-d.ts): `vitest run --typecheck`
      // (make test-sdk-ts) type-checks these, and an error in src fails it.
      tsconfig: './tsconfig.typecheck.json',
    },
    environment: 'node',
  },
});
