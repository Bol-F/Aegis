export const NAME = /^[a-z][a-z0-9-]{1,62}$/;

export const hoursError = 'Enter a whole number from 1 to 24.';

export function parseHours(text: string): number | null {
  if (!/^\d{1,2}$/.test(text)) return null;
  const hours = Number(text);
  return hours >= 1 && hours <= 24 ? hours : null;
}
