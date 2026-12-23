import type { Verification as VerificationValue } from '../api/types.ts';
import { verificationLabel } from '../labels.ts';
import { DateTime } from './Time.tsx';

export function Verification({ value }: { value: VerificationValue }) {
  const label = verificationLabel(value);
  return (
    <div className="verification">
      <p className="verification-badges">
        {label.badges.map((badge, index) => (
          <span key={badge} className="badge" data-tone={index === 0 ? label.tone : 'plain'}>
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
