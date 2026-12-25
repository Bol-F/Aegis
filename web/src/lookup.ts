/**
 * Finds the words for a value from the server or the address. A value such as
 * `constructor` is allowed there, and every object has a property of that name.
 */
export function lookup<T>(table: Readonly<Record<string, T>>, key: string | null): T | undefined {
  return key !== null && Object.hasOwn(table, key) ? table[key] : undefined;
}
