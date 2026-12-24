import { useEffect, useRef, useState } from 'react';

const STILL_MS = 10_000;

export interface HeldRow<T> {
  item: T;
  /** It went away while its row was held in place. */
  gone: boolean;
}

/** Keeps the rows that someone has in front of them, with their newest values. */
export function hold<T>(
  held: readonly T[] | null,
  current: readonly T[],
  keyOf: (item: T) => string,
): { rows: HeldRow<T>[]; fresh: T[] } {
  if (held === null) return { rows: current.map((item) => ({ item, gone: false })), fresh: [] };
  const latest = new Map(current.map((item) => [keyOf(item), item]));
  const known = new Set(held.map(keyOf));
  return {
    rows: held.map((item) => {
      const now = latest.get(keyOf(item));
      return { item: now ?? item, gone: now === undefined };
    }),
    fresh: current.filter((item) => !known.has(keyOf(item))),
  };
}

/**
 * No row moves under a pointer, a finger or the keyboard. Until ten seconds after
 * the last use, new rows wait and those that went away keep their place.
 */
export function useHeldRows<T>(current: readonly T[]) {
  const [held, setHeld] = useState<readonly T[] | null>(null);
  const timer = useRef<number | undefined>(undefined);
  useEffect(
    () => () => {
      window.clearTimeout(timer.current);
    },
    [],
  );
  return {
    held,
    /** Call it for every sign that someone uses the list. */
    use: () => {
      window.clearTimeout(timer.current);
      timer.current = window.setTimeout(() => {
        setHeld(null);
      }, STILL_MS);
      setHeld((before) => before ?? current);
    },
    release: () => {
      window.clearTimeout(timer.current);
      setHeld(null);
    },
  };
}
