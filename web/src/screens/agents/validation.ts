export const NAME = /^[a-z][a-z0-9-]{1,62}$/;

export const hoursError = 'Enter a whole number from 1 to 24.';

export function parseHours(text: string): number | null {
  if (!/^\d{1,2}$/.test(text)) return null;
  const hours = Number(text);
  return hours >= 1 && hours <= 24 ? hours : null;
}

export const daysLabel = 'Days the agent may renew it';

export const daysHint = 'From 0 to 90. With 0, only an operator can replace the token.';

export const daysError = 'Enter a whole number from 0 to 90.';

export function parseDays(text: string): number | null {
  if (!/^\d{1,2}$/.test(text)) return null;
  const days = Number(text);
  return days <= 90 ? days : null;
}
