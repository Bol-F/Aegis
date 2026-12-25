import { describe, expect, it } from 'vitest';
import type { Feature, Role } from './api/types.ts';
import {
  backLabel,
  canOpen,
  homePath,
  matchRoute,
  navigationFor,
  pageOf,
  paths,
} from './routes.ts';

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
    expect(matchRoute('/overview')).toEqual({ name: 'overview' });
    expect(matchRoute('/events')).toEqual({ name: 'events' });
    expect(matchRoute('/events/')).toEqual({ name: 'events' });
    expect(matchRoute('/calls')).toEqual({ name: 'calls' });
    expect(matchRoute('/calls/a')).toEqual({ name: 'call', id: 'a' });
    expect(matchRoute('/approvals/a')).toEqual({ name: 'approval', id: 'a' });
    expect(matchRoute('/agents/a')).toEqual({ name: 'agent', id: 'a' });
    expect(matchRoute('/policies/p4')).toEqual({ name: 'policy', revision: 'p4' });
  });

  it('round-trips an ID that holds a slash', () => {
    expect(matchRoute(paths.call('a/b?c'))).toEqual({ name: 'call', id: 'a/b?c' });
  });

  it.each([
    '/',
    '/overview/1',
    '/events/1',
    '/nothing',
    '/calls/a/b',
    '/calls/%E0%A4%A',
    '/calls/%',
  ])('refuses %s', (path) => {
    expect(matchRoute(path)).toBeNull();
  });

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

describe('backLabel', () => {
  it.each([
    [paths.overview(), 'Back to the overview'],
    [paths.events(), 'Back to events'],
    [`${paths.events()}?decision=deny`, 'Back to filtered events'],
    [paths.calls('unknown'), 'Back to calls by state'],
    [paths.call('a'), 'Back to the call'],
    [paths.approvals(), 'Back to reviews'],
    [paths.approval('a'), 'Back to the review'],
    [paths.agents(), 'Back to agents'],
    [paths.agent('a'), 'Back to the agent'],
    [paths.integrations(), 'Back to integrations'],
    [paths.policies(), 'Back to policies'],
    [paths.policy('p4'), 'Back to p4'],
    [paths.health(), 'Back to health'],
    ['/nothing', 'Back'],
  ])('names the page at %s', (to, label) => {
    expect(backLabel(to, paths.call('b'))).toBe(label);
  });

  it('tells one review or state from another', () => {
    expect(backLabel(paths.calls('denied'), '/calls')).toBe('Back to the previous state');
    expect(backLabel(paths.approval('a'), paths.approval('b'))).toBe('Back to the previous review');
  });
});

describe('navigation', () => {
  it('follows the role', () => {
    const all = ['Overview', 'Events', 'Reviews', 'Agents', 'Integrations', 'Policies', 'Health'];
    expect(labels(['analyst'])).toEqual(all);
    expect(labels(['operator'])).toEqual(all);
    expect(labels(['reviewer'])).toEqual(['Reviews']);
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
    expect(canOpen('calls', me)).toBe(false);
    expect(homePath(me)).toBe('/approvals');
  });

  it('starts each person where their work is', () => {
    const home = (roles: Role[], features = everything) => homePath({ roles, features });
    expect(home(['operator'])).toBe('/overview');
    expect(home(['analyst'])).toBe('/overview');
    expect(home(['analyst', 'reviewer'])).toBe('/overview');
    expect(home(['developer'])).toBe('/events');
    expect(home([])).toBeNull();
    // Without the health answer nobody could say that nothing needs a person.
    expect(home(['operator'], ['events'])).toBe('/events');
  });
});
