import { describe, expect, it } from 'vitest';
import type { Feature, Role } from './api/types.ts';
import { canOpen, homePath, matchRoute, navigationFor, pageOf, paths } from './routes.ts';

const everything: Feature[] = [
  'events',
  'agents',
  'integrations',
  'policies',
  'health',
  'approvals',
  'reconcile',
  'mcp',
];

function labels(roles: Role[], features = everything): string[] {
  return navigationFor({ roles, features }).flatMap((group) =>
    group.items.map((item) => item.label),
  );
}

describe('matchRoute', () => {
  it('matches every screen', () => {
    expect(matchRoute('/events')).toEqual({ name: 'events' });
    expect(matchRoute('/events/')).toEqual({ name: 'events' });
    expect(matchRoute('/calls/a')).toEqual({ name: 'call', id: 'a' });
    expect(matchRoute('/approvals/a')).toEqual({ name: 'approval', id: 'a' });
    expect(matchRoute('/agents/a')).toEqual({ name: 'agent', id: 'a' });
    expect(matchRoute('/policies/p4')).toEqual({ name: 'policy', revision: 'p4' });
  });

  it('round-trips an ID that holds a slash', () => {
    expect(matchRoute(paths.call('a/b?c'))).toEqual({ name: 'call', id: 'a/b?c' });
  });

  it.each(['/', '/calls', '/events/1', '/nothing', '/calls/a/b', '/calls/%E0%A4%A', '/calls/%'])(
    'refuses %s',
    (path) => {
      expect(matchRoute(path)).toBeNull();
    },
  );

  it.each([
    'javascript:alert(1)/events',
    'https:/events',
    'evil.example/events',
    'events',
    '//events',
    '',
  ])('refuses %j, which is no path of this app', (path) => {
    expect(matchRoute(path)).toBeNull();
  });
});

describe('pageOf', () => {
  it('tells the editor from the policy, and no filter from another', () => {
    expect(pageOf('/policies/p4', '')).toBe('/policies/p4');
    expect(pageOf('/policies/p4', '?mode=edit')).not.toBe(pageOf('/policies/p4', ''));
    expect(pageOf('/policies/p4', '?mode=other')).toBe('/policies/p4');
    expect(pageOf('/events', '?decision=deny')).toBe(pageOf('/events', '?agent=a'));
  });
});

describe('navigation', () => {
  it('follows the role', () => {
    const all = ['Events', 'Pending reviews', 'Agents', 'Integrations', 'Policies', 'Health'];
    expect(labels(['analyst'])).toEqual(all);
    expect(labels(['operator'])).toEqual(all);
    expect(labels(['reviewer'])).toEqual(['Pending reviews']);
    expect(labels(['developer'])).toEqual(['Events', 'Agents', 'Integrations']);
    expect(labels([])).toEqual([]);
  });

  it('follows the features of the server', () => {
    expect(labels(['analyst'], ['events'])).toEqual(['Events']);
    expect(canOpen('health', { roles: ['operator'], features: ['events'] })).toBe(false);
  });

  it('lets a reviewer open a call but not the feed', () => {
    const me = { roles: ['reviewer' as const], features: everything };
    expect(canOpen('call', me)).toBe(true);
    expect(canOpen('events', me)).toBe(false);
    expect(homePath(me)).toBe('/approvals');
  });
});
