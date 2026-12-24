import { useState, useSyncExternalStore } from 'react';

export interface Connection {
  /** Local time of the last usable answer. */
  lastAnswerAt: number | null;
  /** The last request got no usable answer. */
  lost: boolean;
  /** Aegis answered the last request, but only to say that it could not serve it. */
  fault: boolean;
  /** Server clock minus browser clock, in milliseconds. */
  clockOffset: number;
}

let current: Connection = { lastAnswerAt: null, lost: false, fault: false, clockOffset: 0 };
const listeners = new Set<() => void>();

function publish(next: Connection): void {
  current = next;
  for (const listener of listeners) listener();
}

export const connection = {
  answered(serverTime: number | null): void {
    const now = Date.now();
    // The Date header has one-second precision. Assume the middle of that
    // second and ignore small differences so that countdowns do not jitter.
    const measured = serverTime === null ? current.clockOffset : serverTime + 500 - now;
    const drifted = Math.abs(measured - current.clockOffset) > 1500;
    publish({
      lastAnswerAt: now,
      lost: false,
      fault: false,
      clockOffset: drifted ? measured : current.clockOffset,
    });
  },
  silent(): void {
    if (!current.lost) publish({ ...current, lost: true, fault: false });
  },
  failing(): void {
    if (!current.fault) publish({ ...current, lost: false, fault: true });
  },
};

/** Longer than any poll and its timeout, so a page that polls never crosses it. */
export const RECENT_MS = 16_000;

/** One answer says nothing about the time after it, so its age decides. */
export function connectionState(
  { lastAnswerAt, lost, fault }: Connection,
  now: number,
): 'lost' | 'fault' | 'connected' | 'quiet' {
  if (lost) return 'lost';
  if (fault) return 'fault';
  return lastAnswerAt !== null && now - lastAnswerAt <= RECENT_MS ? 'connected' : 'quiet';
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function useConnection(): Connection {
  return useSyncExternalStore(subscribe, () => current);
}

// One shared ticking clock. Only components that show a running time use it.

let tick = Date.now();
let timer: ReturnType<typeof setInterval> | undefined;
const tickListeners = new Set<() => void>();

function subscribeTick(listener: () => void): () => void {
  tickListeners.add(listener);
  if (timer === undefined) {
    tick = Date.now();
    timer = setInterval(() => {
      tick = Date.now();
      for (const each of tickListeners) each();
    }, 1000);
  }
  return () => {
    tickListeners.delete(listener);
    if (tickListeners.size === 0) {
      clearInterval(timer);
      timer = undefined;
    }
  };
}

/** Browser time, updated every second. */
export function useNow(): number {
  return useSyncExternalStore(subscribeTick, () => tick);
}

/** Estimated server time, updated every second. */
export function useServerNow(): number {
  const { clockOffset } = useConnection();
  return useNow() + clockOffset;
}

export function serverNow(): number {
  return Date.now() + current.clockOffset;
}

/** An answer that takes longer than this is missing, and no number looks like none. */
const PATIENCE_MS = 2000;

/** True while the first answer can still be on its way. */
export function usePatience(): boolean {
  const [start] = useState(() => Date.now());
  return useNow() - start <= PATIENCE_MS;
}
