import { useEffect, useEffectEvent, useLayoutEffect, useRef, type FocusEvent } from 'react';

const nobody = () => document.activeElement === null || document.activeElement === document.body;

/**
 * Moves focus to the title of what is now in `place`, or of the part around it.
 * Only a change of the whole page leads to the title of the page.
 */
const focusTitle = (place: Element | null) => {
  const title =
    (place?.isConnected
      ? (place.querySelector<HTMLElement>('h1, h2, h3, h4') ??
        place.closest('section, dialog')?.querySelector<HTMLElement>('h2, h3') ??
        place.closest('.call-view')?.querySelector<HTMLElement>('.page-heading'))
      : null) ?? document.querySelector<HTMLElement>('dialog[open] h2, h1');
  if (!title) return;
  if (!title.hasAttribute('tabindex')) title.tabIndex = -1;
  title.focus();
};

/**
 * Keeps the keyboard in place when a poll or an answer removes the control that
 * had focus. Spread the result on the region that holds the control. Once
 * `gone` is true, focus that was lost from the region moves to the target.
 */
export function useFocusRescue(gone: boolean, target: () => HTMLElement | null) {
  const inside = useRef(false);
  const find = useEffectEvent(target);

  useEffect(() => {
    if (!gone || !inside.current) return;
    inside.current = false;
    // Never take focus from something the person moved to in the meantime.
    if (nobody()) find()?.focus();
  }, [gone]);

  return {
    onFocus: () => {
      inside.current = true;
    },
    // React reports no blur for a control that it removes, so `inside` stays
    // true for it. A busy control loses focus by being disabled, which is not
    // the person leaving. The active element covers a window that loses focus.
    onBlur: (event: FocusEvent<HTMLElement>) => {
      const region = event.currentTarget;
      inside.current =
        region.contains(event.relatedTarget) ||
        region.contains(document.activeElement) ||
        event.target.matches(':disabled');
    },
  };
}

const CONTROLS = 'a[href], button:not(:disabled)';

/**
 * Keeps the keyboard near its place in a list when an answer moves or removes the
 * row or the button that had focus. It stays with a row that is still there, and
 * otherwise goes to what has that position now, or to the title if nothing is
 * left. Spread the result on an element around the list.
 */
export function useListFocus() {
  const place = useRef<{
    list: HTMLElement;
    around: Element | null;
    position: number;
    key: string | undefined;
  } | null>(null);

  // The component that shows the list calls this, so it runs after each change.
  useEffect(() => {
    if (place.current === null) return;
    if (!nobody()) return;
    const { list, around, position, key } = place.current;
    place.current = null;
    const left = list.isConnected ? [...list.querySelectorAll<HTMLElement>(CONTROLS)] : [];
    const same =
      key === undefined ? undefined : left.find((each) => each.dataset['focusKey'] === key);
    const next = same ?? left[position] ?? left.at(-1);
    if (next) next.focus();
    else focusTitle(around);
  });

  return {
    onFocus: ({ currentTarget: list, target }: FocusEvent<HTMLElement>) => {
      const position = [...list.querySelectorAll(CONTROLS)].indexOf(target);
      const key = target.dataset['focusKey'];
      place.current = position === -1 ? null : { list, around: list.parentElement, position, key };
    },
    onBlur: ({ currentTarget: list, relatedTarget }: FocusEvent<HTMLElement>) => {
      // The active element covers a window that loses focus.
      const stays = list.contains(relatedTarget) || list.contains(document.activeElement);
      if (!stays) place.current = null;
    },
  };
}

/**
 * For a part of the page that goes away as a whole, such as an error with its
 * button. Focus that was inside moves to the title of what comes in its place.
 * Put the ref on that part.
 */
export function useLeavingFocus<Region extends HTMLElement>() {
  const region = useRef<Region>(null);
  useLayoutEffect(() => {
    const element = region.current;
    const place = element?.parentElement ?? null;
    return () => {
      if (!element?.contains(document.activeElement)) return;
      // The rest of the page is in place only after this.
      queueMicrotask(() => {
        if (nobody()) focusTitle(place);
      });
    };
  }, []);
  return region;
}

/**
 * A control that waits for an answer is disabled, and it drops the focus. Call
 * this before that, and call the result once the control can be used again.
 */
export function holdFocus(): () => void {
  const control = document.activeElement;
  return () => {
    if (nobody() && control instanceof HTMLElement) control.focus();
  };
}

/** Leads to what has to be corrected first. The errors must be on the page already. */
export function focusFirstError(form: HTMLElement): void {
  form.querySelector<HTMLElement>('[aria-invalid="true"], [data-invalid] input')?.focus();
  // A form that waits for an answer disables its fields, and they drop the focus.
  if (nobody()) form.querySelector<HTMLElement>('button[type="submit"]')?.focus();
}

/**
 * Safari does not focus a button or a link that is clicked. Going back and the
 * rescue above need to know where someone was, so every browser does the same.
 */
export function focusWhatIsClicked(): void {
  const focus = ({ target }: MouseEvent) => {
    if (!(target instanceof Element)) return;
    const control = target.closest<HTMLElement>('a[href], button, input, summary');
    if (control !== document.activeElement) control?.focus({ preventScroll: true });
  };
  document.addEventListener('click', focus, { capture: true });
}
