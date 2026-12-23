import { describe, expect, it, vi } from 'vitest';
import { Resource } from './resource.ts';

/** A server that answers when the test says so. */
function later() {
  const asked: { answer: (value: string) => void; fail: (error: Error) => void }[] = [];
  const load = () =>
    new Promise<string>((answer, fail) => {
      asked.push({ answer, fail });
    });
  return { asked, load };
}

describe('a record that is read again', () => {
  it('answers what the server has now, and not what an earlier read saw', async () => {
    const { asked, load } = later();
    const resource = new Resource(load);
    const before = resource.refresh();
    const now = resource.reread();
    asked[1]?.answer('new');
    asked[0]?.answer('old');
    expect(await now).toBe('new');
    expect(await before).toBeUndefined();
    expect(resource.snapshot()).toMatchObject({ data: 'new', error: undefined, loading: false });
  });

  it('says that it does not know when the read fails, and keeps the old data', async () => {
    const { asked, load } = later();
    const resource = new Resource(load);
    resource.replace('kept');
    const now = resource.reread();
    asked[0]?.fail(new Error('no answer'));
    expect(await now).toBeUndefined();
    expect(resource.snapshot()).toMatchObject({ data: 'kept', loading: false, askedAt: null });
    expect(resource.snapshot().error).toBeInstanceOf(Error);
  });

  it('knows since when it waits', async () => {
    const { asked, load } = later();
    const resource = new Resource(load);
    expect(resource.snapshot().askedAt).toBeNull();
    const done = resource.refresh();
    const { askedAt } = resource.snapshot();
    expect(askedAt).not.toBeNull();
    // Whoever asks while a read is running joins it, and it does not start anew.
    void resource.refresh();
    expect(resource.snapshot().askedAt).toBe(askedAt);
    asked[0]?.answer('here');
    await done;
    expect(resource.snapshot().askedAt).toBeNull();
    expect(asked).toHaveLength(1);
  });

  it('still waits when it asks anew, and no longer when nobody listens', () => {
    vi.useFakeTimers();
    const { load } = later();
    const resource = new Resource(load);
    const leave = resource.subscribe(() => undefined);
    void resource.refresh();
    const { askedAt } = resource.snapshot();
    vi.advanceTimersByTime(3000);
    void resource.reread();
    expect(resource.snapshot().askedAt).toBe(askedAt);
    leave();
    resource.release();
    expect(resource.snapshot().askedAt).toBeNull();
    vi.useRealTimers();
  });
});
