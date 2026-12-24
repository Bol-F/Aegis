import { decisionLabel, reviewWords, type DecisionForm, type ReviewForm } from '../labels.ts';
import { Icon } from './Icon.tsx';
import type { IconName } from './icons.ts';
import { visible } from './visible.ts';

const icons: Record<DecisionForm, IconName> = {
  deny: 'deny',
  allow: 'allow',
  review: 'review',
  approved: 'approved',
  rejected: 'rejected',
  expired: 'expired',
  invalidated: 'invalidated',
  other: 'other',
};

/**
 * What Aegis ruled. Always a tag with a line icon, so that it cannot be mistaken
 * for an outcome, which has a solid shape and never a frame.
 */
export function Decision({ value }: { value: string }) {
  const { form, word } = decisionLabel(value);
  return (
    <span className="decision" data-form={form}>
      <Icon name={icons[form]} />
      {visible(word)}
    </span>
  );
}

/** How the review ended that a rule asked for. */
export function ReviewResult({ form }: { form: ReviewForm }) {
  return (
    <span className="decision" data-form={form}>
      <Icon name={icons[form]} />
      <span className="visually-hidden">Review: </span>
      {reviewWords[form]}
    </span>
  );
}
