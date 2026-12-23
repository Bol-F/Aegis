// The server sends UTC RFC 3339 times with microseconds. These helpers cut the
// text instead of parsing it, so no digit is lost and no local zone sneaks in.

const RFC3339 = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?Z$/;
const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

export interface UtcParts {
  /** 22 Dec 2026 */
  date: string;
  /** 12:00:02 */
  time: string;
  /** 12:00:02.143 */
  precise: string;
  /** 2026-12-22 */
  day: string;
}

export function utcParts(value: string): UtcParts | null {
  const match = RFC3339.exec(value);
  if (!match) return null;
  const [, year = '', month = '', day = '', time = '', fraction = ''] = match;
  return {
    date: `${String(Number(day))} ${MONTHS[Number(month) - 1] ?? month} ${year}`,
    time,
    precise: `${time}.${fraction.padEnd(3, '0').slice(0, 3)}`,
    day: `${year}-${month}-${day}`,
  };
}

/** Milliseconds since the epoch, for differences only. */
export function toMillis(value: string): number {
  return Date.parse(value);
}

export function utcClock(millis: number): string {
  return new Date(millis).toISOString().slice(11, 19);
}

export function utcDay(millis: number): string {
  return new Date(millis).toISOString().slice(0, 10);
}

/** 02:12, or 1:04:09 above an hour. Never negative. */
export function countdown(millis: number): string {
  const total = Math.max(0, Math.ceil(millis / 1000));
  const hours = Math.floor(total / 3600);
  const minutes = String(Math.floor((total % 3600) / 60)).padStart(2, '0');
  const seconds = String(total % 60).padStart(2, '0');
  return hours > 0 ? `${String(hours)}:${minutes}:${seconds}` : `${minutes}:${seconds}`;
}

/** A short age such as 4 s, 12 min or 3 d. */
export function age(millis: number): string {
  const seconds = Math.max(0, Math.floor(millis / 1000));
  if (seconds < 60) return `${String(seconds)} s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${String(minutes)} min`;
  const hours = Math.floor(minutes / 60);
  if (hours < 48) return `${String(hours)} h`;
  return `${String(Math.floor(hours / 24))} d`;
}

/** Time that is left, such as 45 s, 1 min 35 s or 1 h 50 min. Never negative. */
export function span(millis: number): string {
  const seconds = Math.max(0, Math.ceil(millis / 1000));
  if (seconds < 60) return `${String(seconds)} s`;
  const minutes = Math.floor(seconds / 60);
  const rest = seconds % 60;
  if (minutes < 10) return `${String(minutes)} min${rest === 0 ? '' : ` ${String(rest)} s`}`;
  if (minutes < 60) return `${String(minutes)} min`;
  const hours = Math.floor(minutes / 60);
  const part = minutes % 60;
  return `${String(hours)} h${part === 0 ? '' : ` ${String(part)} min`}`;
}

/** The gap between two events, such as +0.214 s. */
export function gap(from: string, to: string): string {
  const millis = toMillis(to) - toMillis(from);
  if (Number.isNaN(millis) || millis < 0) return '';
  if (millis < 60_000) return `+${(millis / 1000).toFixed(3)} s`;
  return `+${age(millis)}`;
}

/** Reads the value of a datetime-local field as UTC. */
export function fieldToUtc(value: string): string | null {
  const match = /^(\d{4}-\d{2}-\d{2})T(\d{2}:\d{2})(?::(\d{2}))?$/.exec(value);
  if (!match) return null;
  const [, day = '', minute = '', second = '00'] = match;
  const result = `${day}T${minute}:${second}Z`;
  return Number.isNaN(Date.parse(result)) ? null : result;
}

export function utcToField(value: string): string {
  return /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/.exec(value)?.[0] ?? '';
}
