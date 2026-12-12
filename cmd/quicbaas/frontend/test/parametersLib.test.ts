/**
 * parametersLib.test.ts
 *
 * The Parameters view's value and tag helpers: text round-trips through the
 * base64 the parameter store carries, a typed value that does not parse is
 * refused, and tags read and write as "k=v, k=v".
 */

import { describe, it, expect } from 'vitest';
import {
  decodeParameterValue,
  encodeParameterValue,
  formatTags,
  parseTags,
} from '../src/lib/parameters.ts';

describe('encodeParameterValue / decodeParameterValue', () => {
  it('round-trips UTF-8 text through base64', () => {
    const b64 = encodeParameterValue('héllo wörld', 'string');
    expect(b64).toBe('aMOpbGxvIHfDtnJsZA==');
    expect(decodeParameterValue(b64, 'string')).toBe('héllo wörld');
  });

  it('refuses a number value that is not a number', () => {
    expect(() => encodeParameterValue('5432x', 'number')).toThrow('A number value must be a number.');
    expect(() => encodeParameterValue(' ', 'number')).toThrow('A number value must be a number.');
    expect(encodeParameterValue('5432', 'number')).toBe('NTQzMg==');
  });

  it('refuses a json value that is not JSON', () => {
    expect(() => encodeParameterValue('{a:1}', 'json')).toThrow('A json value must be valid JSON.');
    expect(decodeParameterValue(encodeParameterValue('{"a":1}', 'json'), 'json')).toBe('{"a":1}');
  });

  it('takes a binary value as base64 and shows it as base64', () => {
    expect(encodeParameterValue('AAEC\n/w==', 'binary')).toBe('AAEC/w==');
    expect(() => encodeParameterValue('not base64!', 'binary')).toThrow('A binary value must be base64.');
    expect(decodeParameterValue('AAEC/w==', 'binary')).toBe('AAEC/w==');
  });

  it('shows bytes that are not UTF-8 as base64, and an absent value as empty', () => {
    expect(decodeParameterValue('/w==', 'string')).toBe('/w==');
    expect(decodeParameterValue(undefined, 'string')).toBe('');
  });
});

describe('parseTags / formatTags', () => {
  it('reads pairs split by commas or newlines and skips malformed ones', () => {
    expect(parseTags('env=prod, team = core\nnoeq, =x, url=a=b')).toEqual({
      env: 'prod',
      team: 'core',
      url: 'a=b',
    });
    expect(parseTags('')).toEqual({});
  });

  it('writes tags sorted by key', () => {
    expect(formatTags({ team: 'core', env: 'prod' })).toBe('env=prod, team=core');
    expect(formatTags(undefined)).toBe('');
  });
});
