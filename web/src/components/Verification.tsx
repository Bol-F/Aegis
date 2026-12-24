import type { Verification as VerificationValue } from '../api/types.ts';
import { verificationLabel } from '../labels.ts';
import { Icon } from './Icon.tsx';
import type { IconName } from './icons.ts';
import { DateTime } from './Time.tsx';

const icons: Record<ReturnType<typeof verificationLabel>['tone'], IconName> = {
  good: 'verified',
  plain: 'unverified',
  warn: 'unverified',
  bad: 'mismatch',
};

/** The seal has its tick wherever the words say that something was verified. */
const signOf = (badge: string, tone: keyof typeof icons): IconName =>
  tone === 'plain' && badge.startsWith('Verified') ? 'verified' : icons[tone];

export function Verification({
  value,
  events,
}: {
  value: VerificationValue;
  /** The events of one call, if it is about them alone. */
  events?: readonly { verified: boolean }[];
}) {
  const label = verificationLabel(value, events);
  return (
    <div className="verification">
      <p className="verification-badges">
        {label.badges.map((badge, index) => (
          <span key={badge} className="badge" data-tone={index === 0 ? label.tone : 'plain'}>
            {index === 0 ? <Icon name={signOf(badge, label.tone)} /> : null}
            {badge}
          </span>
        ))}
      </p>
      <p className="muted">
        {label.explanation}
        {value.reported_at ? (
          <>
            {' '}
            Last report: <DateTime value={value.reported_at} />.
          </>
        ) : null}
      </p>
    </div>
  );
}
