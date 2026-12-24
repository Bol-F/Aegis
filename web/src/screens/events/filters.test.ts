import { describe, expect, it } from 'vitest';
import {
  activeFilters,
  hasFilters,
  mayHideLaterEvents,
  noFilters,
  readFilters,
  toQuery,
  writeFilters,
} from './filters.ts';

const callId = '0dc15ed8-9653-4c71-a221-42e895ae76c9';

describe('filters', () => {
  it('survives a round trip through the address', () => {
    const search = `?call_id=${callId}&agent=triage-bot&tool=incident.close&decision=deny&range=1h`;
    expect(writeFilters(readFilters(search))).toBe(search);
  });

  it('keeps a hostile value as text', () => {
    const filters = { ...noFilters, agent: '<img src=x onerror=alert(1)>&decision=allow' };
    expect(readFilters(writeFilters(filters))).toEqual(filters);
  });

  it('ignores values that make no sense', () => {
    expect(readFilters('?call_id=1&decision=maybe&range=year&from=yesterday')).toEqual(noFilters);
    // Every object has a property of these names.
    expect(readFilters('?range=toString')).toEqual(noFilters);
    expect(readFilters('?range=constructor')).toEqual(noFilters);
    expect(readFilters('?range=custom&from=yesterday')).toEqual({ ...noFilters, range: 'custom' });
    expect(hasFilters(readFilters('?unknown=1'))).toBe(false);
  });

  it('turns a relative range into a start time', () => {
    const now = Date.parse('2026-12-22T12:00:00Z');
    expect(toQuery({ ...noFilters, range: '15m' }, now)).toEqual({
      from: '2026-12-22T11:45:00.000Z',
    });
    expect(toQuery(noFilters, now)).toEqual({});
  });

  it('knows which filters can hide a later event of the same call', () => {
    expect(mayHideLaterEvents({ ...noFilters, decision: 'allow' })).toBe(true);
    expect(mayHideLaterEvents({ ...noFilters, to: '2026-12-22T12:00:00Z' })).toBe(true);
    expect(mayHideLaterEvents({ ...noFilters, agent: 'triage-bot' })).toBe(false);
  });

  it('names every active filter and can take each one away alone', () => {
    const search =
      '?agent=ops%E2%80%AEtxt&decision=deny&range=custom&from=2026-12-22T10%3A00%3A00Z';
    const active = activeFilters(readFilters(search));
    expect(active.map((each) => each.label)).toEqual([
      'Agent: ops\\u{202E}txt',
      'Decision: Denied',
      'From 22 Dec 2026, 10:00:00 UTC',
    ]);
    expect(active.map((each) => activeFilters(each.without).length)).toEqual([2, 2, 2]);
    expect(activeFilters(noFilters)).toEqual([]);
    expect(activeFilters({ ...noFilters, range: '24h' })[0]?.label).toBe('Last 24 hours');
  });
});
