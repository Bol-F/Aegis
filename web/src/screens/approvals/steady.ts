import { useEffect, useRef, useState } from 'react';
import type { Approval } from '../../api/types.ts';

const STILL_MS = 10_000;

export interface SteadyRow {
  approval: Approval;
  /** It ended while its row was held in place. */
  ended: boolean;
}

/** Keeps the rows that someone has in front of them, with their newest values. */
export function holdRows(
  held: readonly Approval[] | null,
  waiting: readonly Approval[],
): { rows: SteadyRow[]; fresh: Approval[] } {
  if (held === null) {
    return { rows: waiting.map((approval) => ({ approval, ended: false })), fresh: [] };
  }
  const current = new Map(waiting.map((approval) => [approval.id, approval]));
  const known = new Set(held.map((approval) => approval.id));
  return {
    rows: held.map((approval) => {
      const latest = current.get(approval.id);
      return { approval: latest ?? approval, ended: latest === undefined };
    }),
    fresh: waiting.filter((approval) => !known.has(approval.id)),
  };
}

/**
 * No row moves under a pointer, a finger or the keyboard. Until ten seconds after
 * the last use, new requests wait behind a button and ended ones keep their place.
 */
export function useSteadyRows(waiting: readonly Approval[]) {
  const [held, setHeld] = useState<readonly Approval[] | null>(null);
  const timer = useRef<number | undefined>(undefined);
  useEffect(
    () => () => {
      window.clearTimeout(timer.current);
    },
    [],
  );
  return {
    ...holdRows(held, waiting),
    /** Call it for every sign that someone uses the list. */
    use: () => {
      window.clearTimeout(timer.current);
      timer.current = window.setTimeout(() => {
        setHeld(null);
      }, STILL_MS);
      setHeld((before) => before ?? waiting);
    },
    release: () => {
      window.clearTimeout(timer.current);
      setHeld(null);
    },
  };
}
