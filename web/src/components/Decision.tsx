import { decisionLabel } from '../labels.ts';
import { visible } from './visible.ts';

/**
 * What Aegis ruled. Always ink and always boxed, so that it cannot be mistaken
 * for an outcome, which is colored and never boxed.
 */
export function Decision({ value, long = false }: { value: string; long?: boolean }) {
  const label = decisionLabel(value);
  return (
    <span className="decision" data-form={label.form}>
      {visible(long ? label.long : label.word)}
    </span>
  );
}
