import { describe, expect, it } from 'vitest';
import type { Agent, Feature, Role } from './api/types.ts';
import { findPlaces, isPartOfId, pagesFor } from './places.ts';

const features: Feature[] = ['events', 'approvals', 'agents', 'integrations', 'policies', 'health'];
const person = (...roles: Role[]) => ({ roles, features });
const agent = (name: string): Agent => ({
  id: `id of ${name}`,
  name,
  status: 'active',
  owner_id: 'o1',
  owner: 'ticket-team',
  epoch: 1,
  etag: 'e1',
  created_at: '2026-12-24T00:00:00Z',
  last_call_at: null,
  credentials: [],
  access: [],
});
const ID = '3f6c1a52-9d1e-4c0b-a7f3-0d9e8b7c6a51';
const names = (places: { name: string }[]) => places.map(({ name }) => name);

describe('findPlaces', () => {
  it('lists every page of the person before anything is typed, and no agent', () => {
    const found = findPlaces('  ', { me: person('operator'), agents: [agent('triage-bot')] });
    expect(names(found.pages)).toEqual([
      'Overview',
      'Events',
      'Reviews',
      'Agents',
      'Integrations',
      'Policies',
      'Health',
      'Calls with an unknown effect',
      'Calls waiting for a reviewer',
    ]);
    expect(found.agents).toEqual([]);
    expect(found.calls).toEqual([]);
  });

  it('offers a reviewer only what a reviewer can open', () => {
    expect(names(pagesFor(person('reviewer')))).toEqual(['Reviews']);
    expect(names(findPlaces('health', { me: person('reviewer'), agents: [] }).pages)).toEqual([]);
  });

  it('puts a name that starts with the words first', () => {
    const agents = [agent('on-call-bot'), agent('bot-one'), agent('BOT-two'), agent('other')];
    const found = findPlaces('Bot', { me: person('operator'), agents });
    expect(names(found.agents)).toEqual(['bot-one', 'BOT-two', 'on-call-bot']);
    expect(found.agents[0]?.to).toBe('/agents/id%20of%20bot-one');
  });

  it('finds a name with invisible characters as the pages show it', () => {
    const agents = [agent('ops\u{202E}txt.exe'), agent('ops')];
    for (const words of ['ops\\u{202E}txt', '\\u{202e}', 'ops\u{202E}t', 'TXT']) {
      const found = findPlaces(words, { me: person('operator'), agents });
      expect(names(found.agents)).toEqual(['ops\u{202E}txt.exe']);
    }
  });

  it('says how many agents have no line', () => {
    const agents = Array.from({ length: 11 }, (_, at) => agent(`bot-${String(at)}`));
    const found = findPlaces('bot', { me: person('operator'), agents });
    expect(found.agents).toHaveLength(8);
    expect(found.more).toBe(3);
  });

  it('opens a call only by its whole ID', () => {
    const me = person('operator');
    expect(findPlaces(` ${ID.toUpperCase()} `, { me, agents: [] }).calls).toEqual([
      { to: `/calls/${ID}`, name: ID, icon: 'send' },
    ]);
    for (const wrong of [ID.slice(0, 8), `${ID}0`, `${ID}/../../agents`, `//${ID}`]) {
      expect(findPlaces(wrong, { me, agents: [] }).calls).toEqual([]);
    }
  });

  it('offers no call to a person who cannot open one', () => {
    const me = { roles: ['developer'] as Role[], features: ['agents'] as Feature[] };
    expect(findPlaces(ID, { me, agents: [] }).calls).toEqual([]);
  });
});

describe('isPartOfId', () => {
  it.each(['3f6c1a52', '3f6c1a52-9d1e', ID.slice(0, 35)])('knows %s as a part', (part) => {
    expect(isPartOfId(part)).toBe(true);
  });
  it.each(['', '3f6', 'facade', 'triage-bot', ID])('does not take "%s" for one', (other) => {
    expect(isPartOfId(other)).toBe(false);
  });
});
