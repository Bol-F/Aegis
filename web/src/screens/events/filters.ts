import type { EventQuery } from '../../api/types.ts';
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
    range: custom || range in ranges ? (range as Filters['range']) : '',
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
