// Type-level guard: SealClient and RestSealClient were type exports, so the
// runtime check in no_seal_client.test.ts cannot see them. Each import below
// must fail to type-check; if either name is exported again, the
// expect-error directive on it goes unused and that is the type error.
import { expectTypeOf, test } from 'vitest';

// @ts-expect-error SealClient was removed (#1559)
import type { SealClient } from '../src/index';
// @ts-expect-error RestSealClient was removed (#1559)
import type { RestSealClient } from '../src/index';

test('SealClient and RestSealClient are not exported', () => {
  expectTypeOf<SealClient>().toBeAny();
  expectTypeOf<RestSealClient>().toBeAny();
});
