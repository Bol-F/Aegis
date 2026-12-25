import type { ReactNode } from 'react';
import type { OutcomeForm, Track } from '../labels.ts';
import type { Gate } from './Gate.tsx';
import { Icon } from './Icon.tsx';
import { OutcomeGlyph } from './Outcome.tsx';

interface CrossingProps {
  /**
   * How far the call got. A line passes the wall only if something was sent, or as
   * a thin arrow where calls can pass and none is meant.
   */
  track: Track | Gate;
  form?: OutcomeForm;
  /** This was true, and nobody knows whether it still is. So nothing here is red. */
  old?: boolean;
  /** What stands below the agent, the wall and the target. */
  children?: ReactNode;
}

/**
 * The way of one call as a drawing: the agent, the wall of Aegis and the target.
 * It is for the eye. The words beside it say the same.
 */
export function Crossing({ track, form, old = false, children }: CrossingProps) {
  const sent = track === 'reached' || track === 'unconfirmed';
  return (
    <div className="crossing" data-track={track} data-form={form} data-old={old ? true : undefined}>
      <span className="crossing-mark">
        <Icon name="agents" />
      </span>
      <span className="crossing-way" data-side="inside" />
      <span className="crossing-wall" />
      <span className="crossing-way" data-side="outside">
        {track === 'open' ? <Icon name="more" /> : null}
      </span>
      <span className="crossing-mark" data-side="outside">
        {sent && form ? <OutcomeGlyph form={form} /> : <Icon name="integrations" />}
      </span>
      {children}
    </div>
  );
}
