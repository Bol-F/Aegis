import { describe, expect, it } from 'vitest';
import type { Agent } from './api/types.ts';
import { operatorEnd, works } from './credentials.ts';

const now = Date.parse('2026-12-23T12:00:00Z');
const credential = (change: Partial<Agent['credentials'][number]>) => ({
  id: 'c',
  kind: 'rest_token' as const,
  hint: 'h',
  state: 'active' as const,
  expires_at: '2026-12-23T12:00:01Z',
  renewable_until: null,
  ...change,
});

describe('operatorEnd', () => {
  it('is the end of the last token that the agent can get itself', () => {
    expect(operatorEnd(credential({}))).toBe('2026-12-23T12:00:01Z');
    const until = '2026-12-30T12:00:00Z';
    expect(operatorEnd(credential({ renewable_until: until }))).toBe(until);
    expect(operatorEnd(credential({ expires_at: null }))).toBeNull();
  });
});

describe('works', () => {
  it('trusts the clock as well as the state that was read a while ago', () => {
    expect(works(credential({}), now)).toBe(true);
    expect(works(credential({}), now + 1000)).toBe(false);
    expect(works(credential({ expires_at: null }), now)).toBe(true);
    expect(works(credential({ state: 'revoked' }), now)).toBe(false);
  });
});
