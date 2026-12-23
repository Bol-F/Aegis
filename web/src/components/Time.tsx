import { utcParts } from '../time.ts';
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
