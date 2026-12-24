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

interface BeforeGateProps {
  gate: Gate;
  /** What stands behind the wall. A phone has room for it only on this side. */
  behind: ReactNode;
  children: ReactNode;
}

/**
 * What is behind the wall, once more before it. Only a phone shows this, and its
 * own cell there says the same to a screen reader.
 */
export function Behind({ children }: { children: ReactNode }) {
  return (
    <span className="gate-behind" aria-hidden="true">
      {children}
    </span>
  );
}

/** The last cell before the wall. */
export function BeforeGate({ gate, behind, children }: BeforeGateProps) {
  return (
    <>
      {behind === null ? null : <Behind>{behind}</Behind>}
      <div className="journey">
        {children}
        <span className="way" data-track={gate} />
      </div>
    </>
  );
}

/** The cell behind the wall. */
export function BehindGate({ gate, children }: { gate: Gate; children: ReactNode }) {
  return (
    <div className="journey" data-track={gate}>
      {gate === 'open' ? <Icon name="more" /> : null}
      <span className="journey-words">{children}</span>
    </div>
  );
}
