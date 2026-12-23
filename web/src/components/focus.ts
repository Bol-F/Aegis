import { useEffect, useEffectEvent, useRef, type FocusEvent } from 'react';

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
    if (document.activeElement === null || document.activeElement === document.body) {
      find()?.focus();
    }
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
