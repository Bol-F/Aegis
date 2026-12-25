import type { ComponentProps } from 'react';
import { Icon } from './Icon.tsx';
import type { IconName } from './icons.ts';

interface ButtonProps extends ComponentProps<'button'> {
  /**
   * `primary` for the main action, and `waiting` for the same one while its form
   * lacks an answer. It can be pressed and leads there. `strong` is for one that
   * restricts or refuses, `danger` for one that stops something, and `risk` for
   * what leads there.
   */
  tone?: 'primary' | 'waiting' | 'plain' | 'strong' | 'danger' | 'risk' | 'quiet';
  busy?: boolean;
  icon?: IconName;
  /** Shows only the icon, always or on a small screen. The text still names it. */
  label?: 'shown' | 'hidden' | 'wide';
}

/** Never a submit button by accident. Forms ask for type="submit" themselves. */
export function Button({
  tone = 'plain',
  busy = false,
  type = 'button',
  icon,
  label = 'shown',
  disabled,
  children,
  ...rest
}: ButtonProps) {
  return (
    <button
      {...rest}
      type={type}
      className="button"
      data-tone={tone}
      data-label={label}
      disabled={disabled === true || busy}
      aria-busy={busy || undefined}
    >
      {icon ? <Icon name={icon} /> : null}
      {icon ? <span className="button-label">{children}</span> : children}
    </button>
  );
}
