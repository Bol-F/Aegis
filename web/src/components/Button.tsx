import type { ComponentProps } from 'react';

interface ButtonProps extends ComponentProps<'button'> {
  /** `primary` for the main action, `strong` for one that restricts or refuses. */
  tone?: 'primary' | 'plain' | 'strong' | 'quiet';
  busy?: boolean;
}

/** Never a submit button by accident. Forms ask for type="submit" themselves. */
export function Button({
  tone = 'plain',
  busy = false,
  type = 'button',
  disabled,
  ...rest
}: ButtonProps) {
  return (
    <button
      {...rest}
      type={type}
      className="button"
      data-tone={tone}
      disabled={disabled === true || busy}
      aria-busy={busy || undefined}
    />
  );
}
