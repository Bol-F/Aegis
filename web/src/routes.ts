import type { CallState, Feature, Me, Role } from './api/types.ts';
import { visible } from './components/visible.ts';

export type Route =
  | { name: 'overview' }
  | { name: 'events' }
  | { name: 'calls' }
  | { name: 'call'; id: string }
  | { name: 'approvals' }
  | { name: 'approval'; id: string }
  | { name: 'agents' }
  | { name: 'agent'; id: string }
  | { name: 'integrations' }
  | { name: 'policies' }
  | { name: 'policy'; revision: string }
  | { name: 'health' };

export type RouteName = Route['name'];

export const paths = {
  overview: () => '/overview',
  events: () => '/events',
  calls: (state: CallState) => `/calls?state=${state}`,
  call: (id: string) => `/calls/${encodeURIComponent(id)}`,
  approvals: () => '/approvals',
  approval: (id: string) => `/approvals/${encodeURIComponent(id)}`,
  agents: () => '/agents',
  agent: (id: string) => `/agents/${encodeURIComponent(id)}`,
  integrations: () => '/integrations',
  policies: () => '/policies',
  policy: (revision: string) => `/policies/${encodeURIComponent(revision)}`,
  health: () => '/health',
};

function decode(segment: string): string | null {
  try {
    const value = decodeURIComponent(segment);
    return value === '' ? null : value;
  } catch {
    return null;
  }
}

export function matchRoute(path: string): Route | null {
  // Anything else could name another site or a script.
  if (!/^\/(?!\/)/.test(path)) return null;
  const segments = path.replace(/\/+$/, '').split('/').slice(1);
  const [section, rawId] = segments;
  if (segments.length === 1) {
    switch (section) {
      case 'overview':
      case 'events':
      case 'calls':
      case 'approvals':
      case 'agents':
      case 'integrations':
      case 'policies':
      case 'health':
        return { name: section };
      default:
        return null;
    }
  }
  if (segments.length !== 2 || rawId === undefined) return null;
  const id = decode(rawId);
  if (id === null) return null;
  switch (section) {
    case 'calls':
      return { name: 'call', id };
    case 'approvals':
      return { name: 'approval', id };
    case 'agents':
      return { name: 'agent', id };
    case 'policies':
      return { name: 'policy', revision: id };
    default:
      return null;
  }
}

export type CallList = 'events' | 'calls';

/** Reads the address of a list of calls. `null` if it names anything else. */
export function callListAt(address: string | null): { name: CallList; search: string } | null {
  const [path = '', query = ''] = (address ?? '').split('?');
  const name = matchRoute(path)?.name;
  return name === 'events' || name === 'calls'
    ? { name, search: query === '' ? '' : `?${query}` }
    : null;
}

export type EditorMode = 'edit' | 'revert';

/** The page of a policy becomes its editor when the address says so. */
export function editorMode(search: string): EditorMode | null {
  const mode = new URLSearchParams(search).get('mode');
  return mode === 'edit' || mode === 'revert' ? mode : null;
}

/** Names the page that an address shows. A filter does not make another page. */
export function pageOf(path: string, search: string): string {
  const mode = matchRoute(path)?.name === 'policy' ? editorMode(search) : null;
  return mode === null ? path : `${path}?mode=${mode}`;
}

/** Names the page at `to` for the link that leads back there from `here`. */
export function backLabel(to: string, here: string): string {
  const [path = '', query = ''] = to.split('?');
  const route = matchRoute(path);
  switch (route?.name) {
    case 'overview':
      return 'Back to the overview';
    case 'events':
      return query === '' ? 'Back to events' : 'Back to filtered events';
    case 'calls':
      return matchRoute(here)?.name === 'calls'
        ? 'Back to the previous state'
        : 'Back to calls by state';
    case 'call':
      return 'Back to the call';
    case 'approvals':
      return 'Back to reviews';
    case 'approval':
      return matchRoute(here)?.name === 'approval'
        ? 'Back to the previous review'
        : 'Back to the review';
    case 'agents':
      return 'Back to agents';
    case 'agent':
      return 'Back to the agent';
    case 'integrations':
      return 'Back to integrations';
    case 'policies':
      return 'Back to policies';
    case 'policy':
      return `Back to ${visible(route.revision)}`;
    case 'health':
      return 'Back to health';
    case undefined:
      return 'Back';
  }
}

type Access = Pick<Me, 'roles' | 'features'>;

/** Others see only the agents they own, and only what those did. */
export function seesAllAgents({ roles }: Pick<Me, 'roles'>): boolean {
  return roles.includes('analyst') || roles.includes('operator');
}

function allows(me: Access, feature: Feature, roles: readonly Role[]): boolean {
  return me.features.includes(feature) && me.roles.some((role) => roles.includes(role));
}

/** Decides what to show. The server still decides what may be read or changed. */
export function canOpen(name: RouteName, me: Access): boolean {
  switch (name) {
    case 'overview':
      return canOpen('health', me);
    case 'events':
    case 'calls':
      return allows(me, 'events', ['analyst', 'operator', 'developer']);
    case 'call':
      // A reviewer reaches one call through its review. The server checks which.
      return canOpen('events', me) || allows(me, 'approvals', ['reviewer']);
    case 'approvals':
    case 'approval':
      return allows(me, 'approvals', ['reviewer', 'analyst', 'operator']);
    case 'agents':
    case 'agent':
      return allows(me, 'agents', ['analyst', 'operator', 'developer']);
    case 'integrations':
      return allows(me, 'integrations', ['analyst', 'operator', 'developer']);
    case 'policies':
    case 'policy':
      return allows(me, 'policies', ['analyst', 'operator']);
    case 'health':
      return allows(me, 'health', ['analyst', 'operator']);
  }
}

export interface NavItem {
  route: 'overview' | 'events' | 'approvals' | 'agents' | 'integrations' | 'policies' | 'health';
  label: string;
  path: string;
}

export interface NavGroup {
  label: string;
  items: NavItem[];
}

const navigation: NavGroup[] = [
  {
    label: 'Investigate',
    items: [
      { route: 'overview', label: 'Overview', path: paths.overview() },
      { route: 'events', label: 'Events', path: paths.events() },
    ],
  },
  {
    label: 'Review',
    items: [{ route: 'approvals', label: 'Reviews', path: paths.approvals() }],
  },
  {
    label: 'Configure',
    items: [
      { route: 'agents', label: 'Agents', path: paths.agents() },
      { route: 'integrations', label: 'Integrations', path: paths.integrations() },
      { route: 'policies', label: 'Policies', path: paths.policies() },
    ],
  },
  { label: 'Operations', items: [{ route: 'health', label: 'Health', path: paths.health() }] },
];

export function navigationFor(me: Access): NavGroup[] {
  return navigation
    .map((group) => ({ ...group, items: group.items.filter((item) => canOpen(item.route, me)) }))
    .filter((group) => group.items.length > 0);
}

/** Where to go after sign-in: what needs a person, the queue or the own events. */
export function homePath(me: Access): string | null {
  return navigationFor(me)[0]?.items[0]?.path ?? null;
}

const parents: Partial<Record<RouteName, NavItem['route']>> = {
  call: 'events',
  calls: 'events',
  approval: 'approvals',
  agent: 'agents',
  policy: 'policies',
};

export function sectionOf(name: RouteName): NavItem['route'] {
  return parents[name] ?? (name as NavItem['route']);
}
