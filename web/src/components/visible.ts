const HIDDEN = /[\p{Cc}\p{Cf}]/gu;

/**
 * Makes control and direction characters visible. A label that reverses or
 * hides part of itself must not change how the evidence around it reads.
 */
export function visible(value: string): string {
  return value.replace(HIDDEN, (character) => {
    const code = character.codePointAt(0) ?? 0;
    return `\\u{${code.toString(16).toUpperCase().padStart(4, '0')}}`;
  });
}
