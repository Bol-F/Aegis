import type { EventQuery } from '../../api/types.ts';
import { visible } from '../../components/visible.ts';
import { decisionLabel, shortId } from '../../labels.ts';
import { utcParts } from '../../time.ts';

export const ranges = {
  '15m': { label: 'Last 15 minutes', minutes: 15 },
  '1h': { label: 'Last hour', minutes: 60 },
  '24h': { label: 'Last 24 hours', minutes: 24 * 60 },
} as const;

export type RangeName = keyof typeof ranges;

export interface Filters {
  callId: string;
  agent: string;
  tool: string;
  decision: string;
  /** Empty for any time, or `custom` when `from` or `to` is set. */
  range: '' | RangeName | 'custom';
  from: string;
  to: string;
}

export const noFilters: Filters = {
  callId: '',
  agent: '',
  tool: '',
  decision: '',
  range: '',
  from: '',
  to: '',
};

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const DECISIONS = ['deny', 'allow', 'require_approval'];

export function isCallId(value: string): boolean {
  return UUID.test(value);
}

/** Reads filters from the address. Values that make no sense are ignored. */
export function readFilters(search: string): Filters {
  const params = new URLSearchParams(search);
  const get = (name: string) => params.get(name) ?? '';
  const range = get('range');
  const callId = get('call_id');
  const decision = get('decision');
  const custom = range === 'custom';
  return {
    callId: isCallId(callId) ? callId.toLowerCase() : '',
    agent: get('agent'),
    tool: get('tool'),
    decision: DECISIONS.includes(decision) ? decision : '',
    range: custom || Object.hasOwn(ranges, range) ? (range as Filters['range']) : '',
    from: custom && utcParts(get('from')) ? get('from') : '',
    to: custom && utcParts(get('to')) ? get('to') : '',
  };
}

/** A stable query string, so that equal filters share one address. */
export function writeFilters(filters: Filters): string {
  const params = new URLSearchParams();
  if (filters.callId) params.set('call_id', filters.callId);
  if (filters.agent) params.set('agent', filters.agent);
  if (filters.tool) params.set('tool', filters.tool);
  if (filters.decision) params.set('decision', filters.decision);
  if (filters.range) params.set('range', filters.range);
  if (filters.range === 'custom') {
    if (filters.from) params.set('from', filters.from);
    if (filters.to) params.set('to', filters.to);
  }
  return params.size > 0 ? `?${params.toString()}` : '';
}

export function hasFilters(filters: Filters): boolean {
  return writeFilters(filters) !== '';
}

export interface ActiveFilter {
  key: string;
  label: string;
  /** What is left when this one is removed. */
  without: Filters;
}

/** Every filter that is on, in words. */
export function activeFilters(filters: Filters): ActiveFilter[] {
  const active: ActiveFilter[] = [];
  const add = (key: string, label: string, change: Partial<Filters>) => {
    active.push({ key, label, without: { ...filters, ...change } });
  };
  if (filters.callId) add('callId', `Call ${shortId(filters.callId)}`, { callId: '' });
  if (filters.agent) add('agent', `Agent: ${visible(filters.agent)}`, { agent: '' });
  if (filters.tool) add('tool', `Tool: ${visible(filters.tool)}`, { tool: '' });
  if (filters.decision) {
    add('decision', `Decision: ${decisionLabel(filters.decision).word}`, { decision: '' });
  }
  if (filters.range === 'custom') {
    const times = [
      filters.from && `From ${moment(filters.from)}`,
      filters.to && `Until ${moment(filters.to)}`,
    ].filter(Boolean);
    add('range', times.join(', ') || 'Times not chosen yet', { range: '', from: '', to: '' });
  } else if (filters.range) {
    add('range', ranges[filters.range].label, { range: '' });
  }
  return active;
}

function moment(value: string): string {
  const parts = utcParts(value);
  return parts ? `${parts.date}, ${parts.time} UTC` : visible(value);
}

export function toQuery(filters: Filters, now: number): EventQuery {
  const query: EventQuery = {};
  if (filters.callId) query.call_id = filters.callId;
  if (filters.agent) query.agent = filters.agent;
  if (filters.tool) query.tool = filters.tool;
  if (filters.decision) query.decision = filters.decision;
  if (filters.range === 'custom') {
    if (filters.from) query.from = filters.from;
    if (filters.to) query.to = filters.to;
  } else if (filters.range) {
    query.from = new Date(now - ranges[filters.range].minutes * 60_000).toISOString();
  }
  return query;
}

/**
 * True when the filter can hide a later event of a call that it shows. The
 * state in such a row is what was true at that sequence, not the current one.
 */
export function mayHideLaterEvents(filters: Filters): boolean {
  return filters.decision !== '' || filters.to !== '';
}
