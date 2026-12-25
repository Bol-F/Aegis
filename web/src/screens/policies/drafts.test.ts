import { describe, expect, it, vi } from 'vitest';
import { DraftStore, type SavedDraft } from './drafts.ts';

const draft: SavedDraft = { revision: 'p4', intent: 'edit', content: [] };

describe('DraftStore', () => {
  it('keeps one draft for each revision and purpose', () => {
    const store = new DraftStore();
    const rules = [
      {
        id: 'read',
        kind: 'exact',
        agent_id: 'a',
        integration_id: 'i',
        tool: 'incident.get',
        effect: 'deny' as const,
        reason: 'not_yet',
      },
    ];
    store.save(draft);
    store.save({ ...draft, content: rules });
    store.save({ ...draft, intent: 'revert' });
    expect(store.snapshot()).toHaveLength(2);
    expect(store.find('p4', 'edit')?.content).toEqual(rules);
    store.save({ ...draft, content: '{}' });
    expect(store.find('p4', 'edit')?.content).toBe('{}');
    expect(store.find('p3', 'edit')).toBeUndefined();
  });

  it('tells its readers only about changes', () => {
    const store = new DraftStore();
    const listener = vi.fn();
    store.subscribe(listener);
    store.discard('p4', 'edit');
    expect(listener).not.toHaveBeenCalled();
    store.save(draft);
    store.discard('p4', 'edit');
    expect(listener).toHaveBeenCalledTimes(2);
    expect(store.snapshot()).toEqual([]);
  });
});
