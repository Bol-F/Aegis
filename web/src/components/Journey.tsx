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

/** What Aegis decided first. `null` if the event that says so is not loaded. */
export function FirstDecision({ value }: { value: string | null }) {
  return value === null ? (
    <span className="note note-kept">Decided earlier</span>
  ) : (
    <Decision value={value} />
  );
}

/** What Aegis decided, and what holds the call or ended it. */
export function InsideAegis({ state, reason, decision }: CallStand & { decision: string | null }) {
  const { outcome, inside } = journeyOf(state, reason);
  return (
    <div className="journey">
      <FirstDecision value={decision} />
      {/* Only a vote lets a held call get further than Aegis. */}
      {inside === null && decision === 'require_approval' ? (
        <span className="note note-kept">approved</span>
      ) : null}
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
