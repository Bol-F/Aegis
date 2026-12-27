import type {
  Agent,
  Approval,
  CallPage,
  CallSummary,
  Health,
  Integration,
  Me,
} from '../../api/types.ts';
import { CHECK_MS } from '../../check.ts';
import { endsSoon, operatorEnd, works } from '../../credentials.ts';
import type { IconName } from '../../components/icons.ts';
import { visible } from '../../components/visible.ts';
import { dispatchText, reasonText, toolSetText, toolWords } from '../../labels.ts';
import { lookup } from '../../lookup.ts';
import { isCut, OPEN_LIMIT, stillOpen } from '../../reviewCount.ts';
import { paths } from '../../routes.ts';
import { age, span, toMillis } from '../../time.ts';

// Decides what needs a person now, and in which order. Nothing here is a score:
// every line is one fact from the server and leads to where it is settled.

/** `null` if this person may not read it, `undefined` if no answer came yet. */
type Source<T> = T | null | undefined;

export interface Sources {
  health: Source<Health>;
  reviews: Source<Approval[]>;
  /** The calls whose effect is unknown, the oldest first. */
  unknown: Source<CallPage>;
  agents: Source<Agent[]>;
  /** Only to name what is switched off. */
  integrations: Source<Integration[]>;
}

export interface Need {
  key: string;
  /** `alarm` belongs to unknown effects alone. */
  tone: 'bad' | 'alarm' | 'plain';
  /** What it is about, where the tone does not show it. */
  icon?: IconName;
  /** How long it has lasted or how long is left. `null` if no time matters. */
  time: { span: string; words: string; until?: string } | null;
  title: string;
  /** What nobody may overlook, before the rest. */
  warning?: string;
  text: string;
  /** The requests that end first, if there are several. */
  waiting?: { id: string; what: string; agent: string; until: string }[];
  /** The one call that this is about. */
  call?: Pick<CallSummary, 'agent' | 'integration_id' | 'created_at' | 'dispatched_at'>;
  who: string;
  /** This person can settle it. */
  yours?: boolean;
  /** What the person does at the address. */
  action: string;
  to: string;
}

/** Something that was looked at and needs nobody. */
export interface Clear {
  label: string;
  icon: IconName;
  text: string;
  to: string;
}

/** How far a new installation is on the way to its first governed call. */
export interface Setup {
  /** `null` while closed dispatch hides whether there is a target. */
  connected: boolean | null;
  registered: boolean;
  permitted: boolean;
}

export interface Overview {
  needs: Need[];
  /** True if a list was cut, so there is more than the lines say. */
  more: boolean;
  clear: Clear[];
  /** Set until the first agent has called. */
  setup: Setup | null;
}

/** A card names this many requests. The queue has them all. */
const MOST_WAITING = 4;

/** More lines of one kind become one line that leads to their list. */
export const MOST_OF_ONE_KIND = 4;

const SERVER = 'Needs the person who runs the server';
const NOW = { span: 'Now', words: '' };

type Person = Pick<Me, 'roles' | 'features'>;

export interface Gap {
  what: string;
  cause: string;
  loadedAt: number | null;
}

/** Checks of one moment, which ended for one reason, are one line. */
export function joinGaps(gaps: Gap[]): Gap[] {
  const joined: Gap[] = [];
  for (const gap of gaps) {
    const same = joined.find(
      ({ cause, loadedAt }) =>
        cause === gap.cause &&
        (loadedAt === null || gap.loadedAt === null
          ? loadedAt === gap.loadedAt
          : Math.abs(loadedAt - gap.loadedAt) < CHECK_MS),
    );
    if (!same) {
      joined.push({ ...gap });
      continue;
    }
    same.what += `, ${gap.what.charAt(0).toLowerCase()}${gap.what.slice(1)}`;
    // The line never says that something was seen later than it was.
    if (same.loadedAt !== null && gap.loadedAt !== null) {
      same.loadedAt = Math.min(same.loadedAt, gap.loadedAt);
    }
  }
  return joined;
}

export function findNeeds(sources: Sources, me: Person, now: number): Overview {
  const { health, reviews, unknown, agents, integrations } = sources;
  const setup = health && agents ? setupOf(health, agents) : null;
  const effects = unknown ? unknownEffects(unknown, me, now) : [];
  const waiting = reviews ? openReviews(reviews, me, now) : [];
  const tokens = agents ? credentials(agents, me, now) : [];
  const needs = [
    ...(health ? ledger(health, now) : []),
    ...(health ? dispatch(health, setup, now) : []),
    ...effects,
    ...waiting,
    ...tokens,
    ...(health ? verifier(health, setup, now) : []),
    ...(health ? space(health) : []),
    ...(health ? tools(health) : []),
  ];
  const clear: (Clear | null)[] = [
    health ? clearDispatch(health, integrations) : null,
    health ? clearEvidence(health, now) : null,
    unknown && effects.length === 0
      ? {
          label: 'Effects',
          icon: 'events',
          text: 'No call has an unknown effect.',
          to: paths.calls('unknown'),
        }
      : null,
    reviews && waiting.length === 0
      ? {
          label: 'Reviews',
          icon: 'approvals',
          text: 'No request waits for a reviewer.',
          to: paths.approvals(),
        }
      : null,
    agents ? clearCredentials(agents, tokens.length > 0, now) : null,
    health?.outdated_integrations.length === 0 && (setup === null || setup.connected === true)
      ? {
          label: 'Integrations',
          icon: 'integrations',
          text: 'All use the tools of this release.',
          to: paths.integrations(),
        }
      : null,
  ];
  return {
    needs,
    more: (unknown?.has_more ?? false) || isCut(reviews ?? []),
    clear: clear.filter((each) => each !== null),
    setup,
  };
}

function isOperator(me: Person): boolean {
  return me.roles.includes('operator');
}

function setupOf(health: Health, agents: Agent[]): Setup | null {
  if (agents.some((agent) => agent.last_call_at !== null)) return null;
  const { status } = health.dispatch;
  return {
    // It is only open if something can send, and only then `disabled` if nothing can.
    connected: status === 'open' ? true : status === 'disabled' ? false : null,
    registered: agents.length > 0,
    permitted: agents.some((agent) =>
      agent.access.some(({ verdict }) => verdict.rule !== null && verdict.decision !== 'deny'),
    ),
  };
}

function since(at: string | null, now: number, words: string): NonNullable<Need['time']> {
  return at === null ? NOW : { span: age(now - toMillis(at)), words };
}

function ledger(health: Health, now: number): Need[] {
  const needs: Need[] = [];
  const { verification } = health.evidence;
  const frozen = health.dispatch.status === 'frozen';
  if (verification.status === 'mismatch') {
    needs.push({
      key: 'mismatch',
      tone: 'bad',
      time: since(health.dispatch.since, now, 'since it was found'),
      title: 'Find out why the ledger does not match its evidence',
      text: `The independent verifier found a contradiction. Do not rely on the records before it is explained.${
        frozen ? ' No call leaves Aegis until then.' : ''
      }`,
      who: SERVER,
      action: 'See the evidence',
      to: paths.health(),
    });
  }
  if (!health.ready) {
    needs.push({
      key: 'ready',
      tone: 'bad',
      time: NOW,
      title: 'Find out why Aegis is not ready',
      text: 'New calls fail until it is.',
      who: SERVER,
      action: 'See health',
      to: paths.health(),
    });
  }
  return needs;
}

const closed: Record<string, [title: string, words: string]> = {
  frozen: ['Reopen dispatch', 'since it froze'],
  awaiting_checkpoint: ['Dispatch waits for the independent verifier', 'since it waits'],
  disabled: ['Dispatch is switched off', ''],
};

function dispatch(health: Health, setup: Setup | null, now: number): Need[] {
  const { status, since: at, reason } = health.dispatch;
  const mismatch = health.evidence.verification.status === 'mismatch';
  if (status === 'open' || (status === 'frozen' && mismatch)) return [];
  // Before the first call this is a step of the setup and not a fault.
  if (status === 'disabled' && setup) return [];
  const [title, words] = lookup(closed, status) ?? ['Find out what dispatch does', 'since then'];
  const why = reason === null ? null : reasonText(reason);
  const what = foundClean(health)
    ? 'The verifier found a mismatch, but its newest report finds none. No call leaves Aegis until someone clears the freeze offline.'
    : dispatchText(status)[1];
  return [
    {
      key: 'dispatch',
      tone: 'bad',
      time: since(at, now, words),
      title,
      text: [what, why].filter((each) => each !== null).join(' '),
      who: SERVER,
      action: 'See dispatch',
      to: paths.health(),
    },
  ];
}

/** Someone repaired the evidence, but the freeze has to be cleared by hand. */
function foundClean({ dispatch: { status, since: at }, evidence }: Health): boolean {
  const { status: found, reported_at: reported } = evidence.verification;
  return (
    status === 'frozen' &&
    (found === 'verified' || found === 'partial') &&
    at !== null &&
    reported !== null &&
    toMillis(reported) > toMillis(at)
  );
}

function unknownEffects({ items, has_more: more }: CallPage, me: Person, now: number): Need[] {
  const settles = isOperator(me) && me.features.includes('reconcile');
  const listed = items.length > MOST_OF_ONE_KIND ? items.slice(0, MOST_OF_ONE_KIND - 1) : items;
  const needs = listed.map((call): Need => {
    const resource = visible(call.resource);
    return {
      key: `call:${call.call_id}`,
      tone: 'alarm',
      time: since(call.dispatched_at ?? call.created_at, now, 'without an answer'),
      title: question(call),
      warning: 'Effect unknown. Do not retry.',
      call,
      text: `The request may have reached the target. Aegis blocks new changes to ${resource} until ${
        settles ? 'you record' : 'an operator records'
      } what the receipt shows.`,
      who: settles ? 'You can settle this' : 'Needs an operator',
      yours: settles,
      action: settles ? 'Record the outcome' : 'See the call',
      to: paths.call(call.call_id),
    };
  });
  const rest = items.length - listed.length;
  if (rest > 0) {
    needs.push({
      key: 'calls',
      tone: 'alarm',
      time: NOW,
      title: `Settle ${more ? 'more than ' : ''}${String(rest)} other calls with an unknown effect`,
      warning: 'Do not retry them.',
      text: 'Each blocks new changes to its resource until its outcome is recorded.',
      who: settles ? 'You can settle these' : 'Needs an operator',
      yours: settles,
      action: 'List the calls',
      to: paths.calls('unknown'),
    });
  }
  return needs;
}

/** The same question as above the events. */
function question(call: CallSummary): string {
  const words = toolWords(call.tool);
  const agent = visible(call.agent);
  const resource = visible(call.resource);
  return words
    ? `Did ${agent} ${words.verb} ${resource}?`
    : `Did ${visible(call.tool)} by ${agent} change ${resource}?`;
}

function openReviews(all: Approval[], me: Person, now: number): Need[] {
  const open = stillOpen(all, now).sort((a, b) => a.expires_at.localeCompare(b.expires_at));
  const [first] = open;
  if (!first) return isCut(all) ? [cutList(me)] : [];
  const mine = open.filter((each) => each.can_vote).length;
  const nothing = 'Nothing is sent before someone approves.';
  const count = `${String(open.length)}${isCut(all) ? '+' : ''}`;
  return [
    {
      key: 'reviews',
      tone: 'plain',
      icon: 'review',
      time: {
        span: span(toMillis(first.expires_at) - now),
        until: first.expires_at,
        words: open.length === 1 ? 'until it expires' : 'until the first expires',
      },
      title:
        open.length === 1
          ? '1 request waits for a reviewer'
          : `${count} requests wait for a reviewer`,
      text:
        open.length === 1
          ? `${visible(first.agent)} asks to ${asks(first)} on ${visible(first.target_label)}. ${nothing}`
          : nothing,
      ...(open.length === 1
        ? {}
        : {
            waiting: open.slice(0, MOST_WAITING).map((each) => ({
              id: each.id,
              what: capital(asks(each)),
              agent: visible(each.agent),
              until: each.expires_at,
            })),
          }),
      who: reviewer(mine, open.length, me),
      yours: mine > 0,
      action: mine > 0 ? 'Decide in the queue' : 'See the queue',
      to: paths.approvals(),
    },
  ];
}

/** close INC-2051 */
function asks({ tool, resource }: Approval): string {
  const words = toolWords(tool);
  return `${words ? words.verb : `run ${visible(tool)} on`} ${visible(resource ?? tool)}`;
}

function capital(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** Every listed review is decided, but the server lists no more than this many. */
function cutList(me: Person): Need {
  return {
    key: 'reviews',
    tone: 'plain',
    icon: 'review',
    time: NOW,
    title: 'More requests may wait than Aegis lists',
    text: `Aegis lists the ${String(OPEN_LIMIT)} reviews that expire first. All of them are decided, and others may wait behind them.`,
    who: reviewer(0, 0, me),
    action: 'See the queue',
    to: paths.approvals(),
  };
}

function reviewer(mine: number, open: number, me: Person): string {
  if (mine > 0) {
    if (open === 1) return 'You can decide it';
    return mine === open ? 'You can decide them' : `You can decide ${String(mine)} of them`;
  }
  if (me.roles.includes('reviewer')) return 'Needs another reviewer';
  return isOperator(me) ? 'Needs a reviewer. Operators cannot approve.' : 'Needs a reviewer';
}

interface Token {
  agent: Agent;
  /** `null` if the agent has no credential that works. */
  expiresAt: string | null;
}

/** The working REST tokens that end, and the active agents that have nothing. */
function tokensOf(agents: Agent[], now: number): Token[] {
  return agents.flatMap((agent): Token[] => {
    if (agent.status !== 'active') return [];
    const working = agent.credentials.filter((credential) => works(credential, now));
    if (working.length === 0) return [{ agent, expiresAt: null }];
    const last = working
      .flatMap((credential) => operatorEnd(credential) ?? [])
      .sort()
      .at(-1);
    return last === undefined ? [] : [{ agent, expiresAt: last }];
  });
}

function credentials(agents: Agent[], me: Person, now: number): Need[] {
  const ending = tokensOf(agents, now)
    .filter(({ expiresAt }) => expiresAt === null || endsSoon(expiresAt, now))
    .sort((a, b) => (a.expiresAt ?? '').localeCompare(b.expiresAt ?? ''));
  const who = isOperator(me) ? 'You can settle this' : 'Needs an operator';
  if (ending.length > MOST_OF_ONE_KIND) {
    const without = ending.filter(({ expiresAt }) => expiresAt === null).length;
    const next = ending.find(({ expiresAt }) => expiresAt !== null)?.expiresAt ?? null;
    return [
      {
        key: 'credentials',
        tone: 'plain',
        icon: 'credential',
        time:
          next === null
            ? NOW
            : { span: span(toMillis(next) - now), words: 'until the next expires' },
        title: `Give ${String(ending.length)} agents a new token`,
        text:
          without === 0
            ? 'After a token expires, Aegis refuses every call with it.'
            : `Aegis refuses every call of ${String(without)} of them, because they have no valid credential.`,
        who,
        yours: isOperator(me),
        action: 'List the agents',
        to: paths.agents(),
      },
    ];
  }
  return ending.map(({ agent, expiresAt }) => {
    const name = visible(agent.name);
    const owner = `Its owner is ${visible(agent.owner)}.`;
    const place = {
      key: `agent:${agent.id}`,
      tone: 'plain' as const,
      icon: 'credential' as const,
      who,
      yours: isOperator(me),
      action: isOperator(me) ? 'Rotate credential' : 'See the agent',
      to: paths.agent(agent.id),
    };
    return expiresAt === null
      ? {
          ...place,
          time: NOW,
          title: `Give ${name} a new token`,
          text: `It has no valid credential, so Aegis refuses every call it makes. ${owner}`,
        }
      : {
          ...place,
          time: { span: span(toMillis(expiresAt) - now), words: 'until it expires' },
          title: `Replace the token of ${name}`,
          text: `After that Aegis refuses every call with this token. ${owner}`,
        };
  });
}

function verifier(health: Health, setup: Setup | null, now: number): Need[] {
  const { status, reported_at: at } = health.evidence.verification;
  if (status === 'verified' || status === 'partial' || status === 'mismatch') return [];
  const never = at === null;
  // Before the first call there is nothing yet that anyone relies on.
  if (never && setup) return [];
  return [
    {
      key: 'verifier',
      tone: 'plain',
      time: since(at, now, 'since its last report'),
      title: never ? 'Start the independent verifier' : 'Check the independent verifier',
      text: never
        ? 'It has never reported, so nobody has checked the events against their signatures.'
        : 'It has not reported in time, so nobody checks the newer events.',
      who: SERVER,
      action: 'See the evidence',
      to: paths.health(),
    },
  ];
}

function space({ database }: Health): Need[] {
  if (!database.needs_space || database.space_bytes === null) return [];
  return [
    {
      key: 'space',
      tone: 'plain',
      time: null,
      title: 'Give the database more space',
      text: `It takes ${String(Math.round((100 * database.size_bytes) / database.space_bytes))} percent of its space. When the disk is full, Aegis refuses every call.`,
      who: SERVER,
      action: 'See the health',
      to: paths.health(),
    },
  ];
}

function tools({ outdated_integrations: outdated }: Health): Need[] {
  if (outdated.length > MOST_OF_ONE_KIND) {
    // With an older set the unchanged tools still work.
    const silent = outdated.filter((each) => each.tool_set !== 'older').length;
    return [
      {
        key: 'integrations',
        tone: 'plain',
        time: null,
        title: `Bring the tools of ${String(outdated.length)} integrations up to date`,
        text:
          silent === 0
            ? 'Their new or changed tools stay off until someone runs aegis admin apply.'
            : `Aegis sends nothing to ${silent === outdated.length ? 'any' : String(silent)} of them until someone runs aegis admin apply.`,
        who: SERVER,
        action: 'List the integrations',
        to: paths.integrations(),
      },
    ];
  }
  return outdated.map((each) => ({
    key: `integration:${each.id}`,
    tone: 'plain',
    time: null,
    title:
      each.tool_set === 'older'
        ? `Apply the newer tools for ${visible(each.target_label)}`
        : `Set up the tools of ${visible(each.target_label)} again`,
    text:
      toolSetText(each.tool_set) ??
      `Its tools are in a state that this page does not know: ${visible(each.tool_set)}.`,
    who: SERVER,
    action: 'See the integration',
    to: paths.integrations(),
  }));
}

function clearDispatch(health: Health, integrations: Source<Integration[]>): Clear | null {
  if (!health.ready || health.dispatch.status !== 'open') return null;
  const off = integrations ? switchedOff(integrations) : null;
  return {
    label: 'Dispatch',
    icon: 'send',
    text:
      off === null
        ? 'Aegis sends what it permits, except to what is switched off.'
        : off === ''
          ? 'Aegis sends what it permits.'
          : `Aegis sends what it permits, except to ${off}.`,
    to: off ? paths.integrations() : paths.health(),
  };
}

/** What Aegis sends nothing to, by name if that is one thing. Empty if there is none. */
function switchedOff(integrations: Integration[]): string {
  const targets = integrations.filter((each) => !each.dispatch_enabled);
  const tools = integrations
    .filter((each) => each.dispatch_enabled)
    .flatMap((each) => each.tools.filter((tool) => !tool.dispatch_enabled));
  const [target] = targets;
  const [tool] = tools;
  return [
    target === undefined
      ? null
      : targets.length === 1
        ? visible(target.target_label)
        : `${String(targets.length)} of ${String(integrations.length)} integrations`,
    tool === undefined
      ? null
      : tools.length === 1
        ? visible(tool.name)
        : `${String(tools.length)} tools`,
  ]
    .filter((each) => each !== null)
    .join(' and ');
}

function clearEvidence(health: Health, now: number): Clear | null {
  const { status, verified_seq: seq, reported_at: at } = health.evidence.verification;
  if ((status !== 'verified' && status !== 'partial') || seq === null) return null;
  // The line about the freeze says what the newest report found.
  if (health.dispatch.status === 'frozen') return null;
  // The number and its unit stay on one line.
  const when =
    at === null ? '' : `, checked ${age(now - toMillis(at)).replace(' ', '\u00a0')}\u00a0ago`;
  return {
    label: 'Evidence',
    icon: 'verified',
    text: `No mismatch up to sequence ${seq}${when}.`,
    to: paths.health(),
  };
}

function clearCredentials(agents: Agent[], others: boolean, now: number): Clear | null {
  const next = tokensOf(agents, now)
    .flatMap(({ expiresAt }) => (expiresAt === null ? [] : [expiresAt]))
    .filter((at) => !endsSoon(at, now))
    .sort()[0];
  if (next === undefined) return null;
  return {
    label: others ? 'Other credentials' : 'Credentials',
    icon: 'credential',
    text: `The next one expires in ${age(toMillis(next) - now)}.`,
    to: paths.agents(),
  };
}
