import { describe, expect, it } from 'vitest';
import type { Approval } from '../../api/types.ts';
import { holdRows } from './steady.ts';

const request = (id: string, etag = '1') => ({ id, etag, state: 'pending' }) as Approval;

describe('holdRows', () => {
  it('shows the list as it is while nobody uses it', () => {
    const { rows, fresh } = holdRows(null, [request('a'), request('b')]);
    expect(rows.map((row) => [row.approval.id, row.ended])).toEqual([
      ['a', false],
      ['b', false],
    ]);
    expect(fresh).toEqual([]);
  });

  it('keeps the place of every row and counts what is new', () => {
    const held = [request('a'), request('b')];
    const { rows, fresh } = holdRows(held, [request('new'), request('b', '2')]);
    expect(rows.map((row) => [row.approval.id, row.approval.etag, row.ended])).toEqual([
      ['a', '1', true],
      ['b', '2', false],
    ]);
    expect(fresh.map((each) => each.id)).toEqual(['new']);
  });
});
