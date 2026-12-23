import { journeyOf, toolWords } from '../labels.ts';
import { Decision } from './Decision.tsx';
import { OutcomeGlyph } from './Outcome.tsx';
import { Text } from './Text.tsx';
import { visible } from './visible.ts';

// One call in one row. The border between the two cells is where Aegis ends,
// and the line says how far the call got.

interface CallStand {
  state: string;
  reason: string | null;
}

/** Close INC-1042, or the name of a tool that this page has no words for. */
export function AskedTo({ tool, resource }: { tool: string; resource: string | null }) {
  const words = toolWords(tool);
  const verb = words ? words.verb.charAt(0).toUpperCase() + words.verb.slice(1) : null;
  return (
    <>
      {verb ?? <Text>{tool}</Text>} {resource === null ? null : <Text>{resource}</Text>}
    </>
  );
}

/** What Aegis decided, and what holds the call or ended it. */
export function InsideAegis({
  state,
  reason,
  decision,
  reviewed,
}: CallStand & {
  /** `null` if the event with the decision is not loaded. */
  decision: string | null;
  reviewed: boolean;
}) {
  const { outcome, inside } = journeyOf(state, reason);
  // Only a vote lets a held call get further than Aegis.
  const note = inside ?? (reviewed ? 'approved' : null);
  const first = reviewed ? 'require_approval' : decision;
  return (
    <div className="journey">
      {first === null ? <span className="note">Decided earlier</span> : <Decision value={first} />}
      {inside === null && note !== null ? <span className="note">{note}</span> : null}
      <span className="way" data-track={outcome.track} />
      {inside === null ? null : <span className="note">{visible(inside)}</span>}
    </div>
  );
}

/** What is known at the target. A color or a shape stands only for something that was sent. */
export function AtTarget({ state, reason }: CallStand) {
  const { outcome, inside, target, detail } = journeyOf(state, reason);
  return (
    <div className="journey" data-track={outcome.track}>
      {inside === null ? <OutcomeGlyph form={outcome.form} /> : null}
      <span className="journey-end" data-form={outcome.form}>
        {visible(target)}
      </span>{' '}
      {detail === null ? null : <span className="note">{visible(detail)}</span>}
      {inside === null ? null : <span className="note note-narrow">{visible(inside)}</span>}
    </div>
  );
}
