import { icons, type IconName } from './icons.ts';

/** Always beside a word, or inside a control that has a name. So it is hidden here. */
export function Icon({ name }: { name: IconName }) {
  return (
    <svg className="icon" viewBox="0 0 256 256" aria-hidden="true" focusable="false">
      <path d={icons[name]} />
    </svg>
  );
}
