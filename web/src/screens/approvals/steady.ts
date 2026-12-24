import type { Approval } from '../../api/types.ts';
import { hold, useHeldRows } from '../../steady.ts';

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
  const { rows, fresh } = hold(held, waiting, (approval) => approval.id);
  return { rows: rows.map(({ item, gone }) => ({ approval: item, ended: gone })), fresh };
}

/** New requests wait behind a button, and ended ones keep their place. */
export function useSteadyRows(waiting: readonly Approval[]) {
  const { held, use, release } = useHeldRows(waiting);
  return { ...holdRows(held, waiting), use, release };
}
