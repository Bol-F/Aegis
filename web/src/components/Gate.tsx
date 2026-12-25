import type { ReactNode } from 'react';
import { Icon } from './Icon.tsx';

// What a rule does with the wall. No call is meant, so nothing here is green. An
// open one is a thin arrow, because a dashed line means a call without an answer.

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

interface BehindGateProps {
  gate: Gate;
  /** It is the name of a target. A phone draws no wall, so there a word says it. */
  place?: boolean;
  children: ReactNode;
}

/** The cell behind the wall. */
export function BehindGate({ gate, place = false, children }: BehindGateProps) {
  return (
    <div className="journey" data-track={gate}>
      {gate === 'open' ? <Icon name="more" /> : null}
      <span className="journey-words">
        {place ? <span className="wall-less">at </span> : null}
        {children}
      </span>
    </div>
  );
}
