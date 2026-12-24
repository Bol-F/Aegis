import { journeyOf, reviewOf, toolWords } from '../labels.ts';
import { Decision, ReviewResult } from './Decision.tsx';
import { OutcomeGlyph } from './Outcome.tsx';
import { Text } from './Text.tsx';
import { visible } from './visible.ts';

// One call in one row. The wall between the two cells is where Aegis ends, and
// the line says how far the call got.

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

/** What Aegis decided first. `null` if the event that says so is not loaded. */
export function FirstDecision({ value }: { value: string | null }) {
  return value === null ? (
    <span className="note">Decided earlier</span>
  ) : (
    <Decision value={value} />
  );
}

/** What Aegis decided, and what holds the call or ended it. */
export function InsideAegis({
  state,
  reason,
  decision,
  note = null,
}: CallStand & {
  decision: string | null;
  /** Stands in place of what holds the call, where the list says that already. */
  note?: string | null;
}) {
  const { outcome, inside } = journeyOf(state, reason);
  const reviewed = decision === 'require_approval';
  const review = reviewed ? reviewOf(state) : null;
  const words = note ?? (reviewed && saidByTheTag(state) ? null : inside);
  return (
    <div className="journey">
      {review === null ? <FirstDecision value={decision} /> : <ReviewResult form={review} />}
      {words === null ? null : <span className="note">{visible(words)}</span>}
      <span className="way" data-track={outcome.track} data-form={outcome.form} />
    </div>
  );
}

/** What is known at the target. A color or a shape stands only for something that was sent. */
export function AtTarget({ state, reason }: CallStand) {
  const { outcome, inside, target, detail } = journeyOf(state, reason);
  return (
    <div className="journey" data-track={outcome.track} data-form={outcome.form}>
      {inside === null ? <OutcomeGlyph form={outcome.form} /> : null}
      <span className="journey-words">
        <span className="journey-end" data-form={outcome.form}>
          {visible(target)}
        </span>{' '}
        {detail === null ? null : <span className="note">{visible(detail)}</span>}
      </span>
    </div>
  );
}

/** Review required, Rejected or No longer valid already says why nothing was sent. */
const saidByTheTag = (state: string) => ['pending', 'rejected', 'invalidated'].includes(state);
