import { outcomeLabel, type OutcomeForm } from '../labels.ts';
import { visible } from './visible.ts';

const ring = <circle cx="10" cy="10" r="7.8" className="glyph-line" />;

const shapes: Record<OutcomeForm, React.ReactNode> = {
  stopped: (
    <>
      {ring}
      <path d="M6.500 10h7" className="glyph-line" />
    </>
  ),
  waiting: (
    <>
      {ring}
      <path d="M8 7.300v5.400M12 7.300v5.400" className="glyph-line" />
    </>
  ),
  open: (
    <>
      {ring}
      <path d="M10 5a5 5 0 0 1 0 10z" className="glyph-fill" />
    </>
  ),
  done: (
    <>
      <circle cx="10" cy="10" r="9" className="glyph-fill" />
      <path d="m6 10.400 2.700 2.700 5.300-5.800" className="glyph-cut" />
    </>
  ),
  failed: (
    <>
      <rect x="1.500" y="1.500" width="17" height="17" rx="4" className="glyph-fill" />
      <path d="m6.700 6.700 6.600 6.600m0-6.600-6.600 6.600" className="glyph-cut" />
    </>
  ),
  unknown: (
    <>
      <path d="M10 1.500 18.500 10 10 18.500 1.500 10z" className="glyph-sign" />
      <path
        d="M7.900 8.100c.1-1.200 1-2 2.200-2s2.200.8 2.200 1.900c0 1.400-2 1.600-2 3M10.200 13.700v.1"
        className="glyph-cut"
      />
    </>
  ),
  undone: (
    <>
      {ring}
      <path d="m4.800 15.200 10.400-10.400" className="glyph-line" />
    </>
  ),
  attested: (
    <>
      {ring}
      <circle cx="10" cy="10" r="2.400" className="glyph-fill" />
    </>
  ),
};

export function OutcomeGlyph({ form }: { form: OutcomeForm }) {
  return (
    <svg
      className="glyph"
      data-form={form}
      viewBox="0 0 20 20"
      aria-hidden="true"
      focusable="false"
    >
      {shapes[form]}
    </svg>
  );
}

/** What is known about the target. Never framed, always with a shape. */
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
