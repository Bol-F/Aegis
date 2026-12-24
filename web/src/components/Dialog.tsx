import { useEffect, useEffectEvent, useId, useRef, type ReactNode, type RefObject } from 'react';

interface DialogProps {
  title: string;
  onClose: () => void;
  children: ReactNode;
  /** Where focus goes afterwards, if that element still exists. */
  returnFocus?: RefObject<HTMLElement | null>;
  /** Set to false when closing by accident would lose something. */
  dismissible?: boolean;
}

/**
 * A modal with no default action. Focus starts on the title, so pressing Enter
 * right after it opens does nothing.
 */
export function Dialog({ title, onClose, children, returnFocus, dismissible = true }: DialogProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const titleId = useId();
  const target = useEffectEvent(() => returnFocus?.current);

  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    element.showModal();
    heading.current?.focus();
    return () => {
      element.close();
      const next = target();
      if (!next?.isConnected) return;
      // A control in a title that stays in view would scroll the page to its top.
      next.focus({ preventScroll: true });
      const { top, bottom } = next.getBoundingClientRect();
      if (bottom <= 0 || top >= window.innerHeight) next.scrollIntoView({ block: 'nearest' });
    };
  }, []);

  return (
    <dialog
      ref={dialog}
      className="dialog"
      aria-labelledby={titleId}
      closedby={dismissible ? 'closerequest' : 'none'}
      onCancel={(event) => {
        event.preventDefault();
        if (dismissible) onClose();
      }}
      onClose={() => {
        const element = dialog.current;
        if (!element || element.open) return;
        // Without `closedby`, a second Escape closes a dialog in any case.
        if (dismissible) onClose();
        else element.showModal();
      }}
    >
      <h2 id={titleId} ref={heading} tabIndex={-1}>
        {title}
      </h2>
      {children}
    </dialog>
  );
}
