import { outcomeLabel, type OutcomeForm } from '../labels.ts';
import { visible } from './visible.ts';

const shapes: Record<OutcomeForm, React.ReactNode> = {
  stopped: (
    <>
      <circle cx="8" cy="8" r="6" className="glyph-line" />
      <path d="M4.5 8h7" className="glyph-line" />
    </>
  ),
  waiting: (
    <>
      <circle cx="8" cy="8" r="6" className="glyph-line" />
      <path d="M6.4 5.6v4.8M9.6 5.6v4.8" className="glyph-line" />
    </>
  ),
  open: (
    <>
      <circle cx="8" cy="8" r="6" className="glyph-line" />
      <path d="M8 2a6 6 0 0 0 0 12z" className="glyph-fill" />
    </>
  ),
  done: (
    <>
      <circle cx="8" cy="8" r="7" className="glyph-fill" />
      <path d="M4.8 8.3l2.2 2.2 4.2-4.8" className="glyph-cut" />
    </>
  ),
  failed: (
    <>
      <rect x="1.5" y="1.5" width="13" height="13" className="glyph-fill" />
      <path d="M5 5l6 6M11 5l-6 6" className="glyph-cut" />
    </>
  ),
  unknown: (
    <>
      <circle cx="8" cy="8" r="6.6" className="glyph-line glyph-broken" />
      <path
        d="M6.2 6.4c0-2.4 3.6-2.4 3.6 0 0 1.4-1.8 1.4-1.8 2.8M8 11.2v.6"
        className="glyph-line"
      />
    </>
  ),
  undone: (
    <>
      <circle cx="8" cy="8" r="6.2" className="glyph-line" />
      <path d="M3.6 12.4l8.8-8.8" className="glyph-line" />
    </>
  ),
  attested: (
    <>
      <circle cx="8" cy="8" r="6.2" className="glyph-line" />
      <circle cx="8" cy="8" r="1.6" className="glyph-fill" />
    </>
  ),
};

export function OutcomeGlyph({ form }: { form: OutcomeForm }) {
  return (
    <svg
      className="glyph"
      data-form={form}
      viewBox="0 0 16 16"
      aria-hidden="true"
      focusable="false"
    >
      {shapes[form]}
    </svg>
  );
}

/** What is known about the target. Never boxed, always with a shape. */
export function Outcome({
  state,
  reason,
  full = false,
}: {
  state: string;
  reason: string | null;
  full?: boolean;
}) {
  const label = outcomeLabel(state, reason);
  return (
    <span className="outcome" data-form={label.form}>
      <OutcomeGlyph form={label.form} />
      <span>{visible(full ? label.full : label.short)}</span>
    </span>
  );
}
