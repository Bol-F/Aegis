import type { ReactNode } from 'react';

// What a rule does with the wall. No call is meant, so nothing here is green, and
// the line is dashed: it is where a call may go.

/** Open, opened by a person for one call, or shut. */
export type Gate = 'open' | 'held' | 'stopped';

/** Only what is known to open the wall does. */
export function gateOf(decision: string): Gate {
  return decision === 'allow' ? 'open' : decision === 'require_approval' ? 'held' : 'stopped';
}

/** The widest of a few, for one row about all of them. */
export function widestGate(gates: readonly Gate[]): Gate {
  return gates.includes('open') ? 'open' : gates.includes('held') ? 'held' : 'stopped';
}

/** The last cell before the wall. */
export function BeforeGate({ gate, children }: { gate: Gate; children: ReactNode }) {
  return (
    <div className="journey">
      {children}
      <span className="way" data-track={gate} />
    </div>
  );
}

/** The cell behind the wall. */
export function BehindGate({ gate, children }: { gate: Gate; children: ReactNode }) {
  return (
    <div className="journey" data-track={gate}>
      <span className="journey-words">{children}</span>
    </div>
  );
}
