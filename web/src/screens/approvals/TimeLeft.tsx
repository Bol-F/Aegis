import { useServerNow } from '../../connection.ts';
import { countdown, toMillis } from '../../time.ts';

interface TimeLeftProps {
  expiresAt: string;
  /** Shows the word "left" where no heading says what the time means. */
  spelled?: boolean;
}

/** Counts down to zero and stops. The server decides whether it really expired. */
export function TimeLeft({ expiresAt, spelled = false }: TimeLeftProps) {
  const left = toMillis(expiresAt) - useServerNow();
  return (
    <span className="time-left" data-urgent={left < 60_000 ? true : undefined}>
      <span className="time">{countdown(left)}</span>
      <span className={spelled ? undefined : 'visually-hidden'}> left</span>
    </span>
  );
}
