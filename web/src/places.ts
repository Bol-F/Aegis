import type { Agent, Me } from './api/types.ts';
import type { IconName } from './components/icons.ts';
import { visible } from './components/visible.ts';
import { canOpen, navigationFor, paths } from './routes.ts';

/** Something with an address that a person can go to by its name. */
export interface Place {
  to: string;
  name: string;
  icon: IconName;
  agent?: Agent;
}

interface Found {
  calls: Place[];
  pages: Place[];
  agents: Place[];
  /** Agents that match too, but have no line. */
  more: number;
}

const AGENTS_SHOWN = 8;
const ID = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;
const PART_OF_ID = /^(?=.*\d)[0-9a-f-]{6,35}$/i;

/** The pages that this person can open. */
export function pagesFor(me: Pick<Me, 'roles' | 'features'>): Place[] {
  const pages: Place[] = navigationFor(me)
    .flatMap((group) => group.items)
    .map(({ path, label, route }) => ({ to: path, name: label, icon: route }));
  if (!canOpen('calls', me)) return pages;
  return [
    ...pages,
    { to: paths.calls('unknown'), name: 'Calls with an unknown effect', icon: 'events' },
    { to: paths.calls('pending'), name: 'Calls waiting for a reviewer', icon: 'events' },
  ];
}

/**
 * What starts with the words comes before what only contains them. A name with
 * invisible characters is also found as the pages show it.
 */
function matching(places: Place[], words: string): Place[] {
  const at = ({ name }: Place) => {
    const raw = name.toLowerCase().indexOf(words);
    return raw < 0 ? visible(name).toLowerCase().indexOf(words) : raw;
  };
  return [...places.filter((place) => at(place) === 0), ...places.filter((place) => at(place) > 0)];
}

export function findPlaces(
  query: string,
  { me, agents }: { me: Pick<Me, 'roles' | 'features'>; agents: readonly Agent[] },
): Found {
  const words = query.trim().toLowerCase();
  const pages = pagesFor(me);
  if (words === '') return { calls: [], pages, agents: [], more: 0 };
  const named = matching(
    agents.map((agent) => ({
      to: paths.agent(agent.id),
      name: agent.name,
      icon: 'agents',
      agent,
    })),
    words,
  );
  return {
    calls:
      ID.test(words) && canOpen('call', me)
        ? [{ to: paths.call(words), name: words, icon: 'send' }]
        : [],
    pages: matching(pages, words),
    agents: named.slice(0, AGENTS_SHOWN),
    more: Math.max(0, named.length - AGENTS_SHOWN),
  };
}

/** Looks like a call ID that was cut, as the lists show it. */
export function isPartOfId(query: string): boolean {
  return PART_OF_ID.test(query.trim());
}
