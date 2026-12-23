import { useEffect, useEffectEvent, useLayoutEffect, useRef, type FocusEvent } from 'react';

const nobody = () => document.activeElement === null || document.activeElement === document.body;

const focusTitle = () => {
  // A modal dialog makes the title of the page unreachable.
  const title = document.querySelector<HTMLElement>('dialog[open] h2');
  (title ?? document.querySelector<HTMLElement>('h1'))?.focus();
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
 * Keeps the keyboard near its place in a list when an answer removes the row or
 * the button that had focus. It goes to what has that position now, or to the
 * title if nothing is left. Spread the result on an element around the list.
 */
export function useListFocus() {
  const place = useRef<{ list: HTMLElement; position: number } | null>(null);

  // The component that shows the list calls this, so it runs after each change.
  useEffect(() => {
    if (place.current === null) return;
    if (!nobody()) return;
    const { list, position } = place.current;
    place.current = null;
    const left = list.isConnected ? [...list.querySelectorAll<HTMLElement>(CONTROLS)] : [];
    const next = left[position] ?? left.at(-1);
    if (next) next.focus();
    else focusTitle();
  });

  return {
    onFocus: ({ currentTarget: list, target }: FocusEvent<HTMLElement>) => {
      const position = [...list.querySelectorAll(CONTROLS)].indexOf(target);
      place.current = position === -1 ? null : { list, position };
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
 * button. Focus that was inside moves to the title. Put the ref on that part.
 */
export function useLeavingFocus<Region extends HTMLElement>() {
  const region = useRef<Region>(null);
  useLayoutEffect(() => {
    const element = region.current;
    return () => {
      if (!element?.contains(document.activeElement)) return;
      // The rest of the page is in place only after this.
      queueMicrotask(() => {
        if (nobody()) focusTitle();
      });
    };
  }, []);
  return region;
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
