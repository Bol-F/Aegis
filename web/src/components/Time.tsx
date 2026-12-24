import { toMillis, utcParts } from '../time.ts';
import { Text } from './Text.tsx';

/** 22 Dec 2026, 12:00:02.143 UTC */
export function DateTime({ value, precise = false }: { value: string; precise?: boolean }) {
  const parts = utcParts(value);
  if (!parts) return <Text>{value}</Text>;
  return (
    <time dateTime={value}>
      <span className="time">{parts.date},</span>{' '}
      <span className="time">{precise ? parts.precise : parts.time} UTC</span>
    </time>
  );
}

/** So long ago that a date without its year could mean the wrong one. */
const LONG_AGO_MS = 300 * 24 * 60 * 60 * 1000;

/** 12:00:02, with the date in front if it was another day than `today`. */
export function RowTime({ value, today }: { value: string; today: string }) {
  const parts = utcParts(value);
  if (!parts) return <Text>{value}</Text>;
  const longAgo = toMillis(today) - toMillis(parts.day) > LONG_AGO_MS;
  return (
    <time dateTime={value} className="time">
      {longAgo ? (
        parts.date
      ) : (
        <>
          {parts.day === today ? null : <span className="row-date">{parts.date.slice(0, -5)}</span>}{' '}
          {parts.time}
        </>
      )}
    </time>
  );
}

/** 12:00:02. The column or sentence around it must say UTC. */
export function ClockTime({ value, precise = false }: { value: string; precise?: boolean }) {
  const parts = utcParts(value);
  if (!parts) return <Text>{value}</Text>;
  return (
    <time dateTime={value} className="time">
      {precise ? parts.precise : parts.time}
    </time>
  );
}
