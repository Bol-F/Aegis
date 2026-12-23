import { beforeEach, describe, expect, it, vi } from 'vitest';
import { rememberReturnPath, takeReturnPath } from './returnPath.ts';

const stored = new Map<string, string>();

beforeEach(() => {
  stored.clear();
  vi.stubGlobal('window', {
    sessionStorage: {
      getItem: (key: string) => stored.get(key) ?? null,
      setItem: (key: string, value: string) => stored.set(key, value),
      removeItem: (key: string) => stored.delete(key),
    },
  });
  return () => {
    vi.unstubAllGlobals();
  };
});

describe('return path', () => {
  it('gives the page back once and leaves nothing behind', () => {
    rememberReturnPath('/calls/a');
    expect(stored.size).toBe(1);
    expect(takeReturnPath()).toBe('/calls/a');
    expect(stored.size).toBe(0);
    expect(takeReturnPath()).toBeNull();
  });

  it('keeps the first page through a failed attempt', () => {
    rememberReturnPath('/approvals/a');
    rememberReturnPath('/');
    expect(takeReturnPath()).toBe('/approvals/a');
  });

  it.each([
    ['/events?agent=triage-bot&decision=deny', '/events?agent=triage-bot&decision=deny'],
    ['/events?range=1h&tool=incident.close', '/events?tool=incident.close&range=1h'],
    ['/policies/p4?mode=edit', '/policies/p4?mode=edit'],
    ['/policies/p4?mode=revert', '/policies/p4?mode=revert'],
    ['/overview', '/overview'],
    ['/calls?state=denied&note=text', '/calls?state=denied'],
    ['/calls?state=constructor', '/calls'],
    // Unknown parameters and free text stay out of the storage.
    ['/events?token=synthetic&decision=maybe&next=//evil.example', '/events'],
    ['/events?agent=a+person+typed+this&tool=<b>', '/events'],
    ['/events?call_id=1042&range=custom&from=yesterday', '/events?range=custom'],
    ['/policies/p4?mode=other&note=text', '/policies/p4'],
    ['/calls/a?mode=edit', '/calls/a'],
  ])('keeps of %j only %j', (address, kept) => {
    rememberReturnPath(address);
    expect([...stored.values()]).toEqual([kept]);
    expect(takeReturnPath()).toBe(kept);
  });

  it('checks what the storage gives back', () => {
    stored.set('aegis-return-path', '/events?agent=<b>&decision=deny&x=1');
    expect(takeReturnPath()).toBe('/events?decision=deny');
  });

  it.each([
    'https://evil.example/events',
    '//evil.example/events',
    '///events',
    'javascript:alert(1)/events',
    'https:/events',
    'evil.example/events',
    ' /events',
    '/\\evil.example',
    'javascript:alert(1)',
    '/auth/login',
    '/nothing',
    '/',
    '',
  ])('refuses %j, and removes it', (path) => {
    rememberReturnPath(path);
    expect(stored.size).toBe(0);
    stored.set('aegis-return-path', path);
    expect(takeReturnPath()).toBeNull();
    expect(stored.size).toBe(0);
  });

  it('works without browser storage', () => {
    vi.stubGlobal('window', {
      get sessionStorage(): Storage {
        throw new DOMException('Denied', 'SecurityError');
      },
    });
    rememberReturnPath('/events');
    expect(takeReturnPath()).toBeNull();
  });
});
