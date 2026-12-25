import {
  useEffect,
  useEffectEvent,
  useId,
  useRef,
  useState,
  type ComponentProps,
  type ReactNode,
  type RefObject,
} from 'react';
import { AnnouncedHere } from './Announcer.tsx';
import { Button } from './Button.tsx';

/** The time in which a second press still belongs to a double-click. */
const DOUBLE_MS = 500;

interface DialogProps {
  title: string;
  onClose: () => void;
  children: ReactNode;
  /** Where focus goes afterwards, if that element still exists. */
  returnFocus?: RefObject<HTMLElement | null>;
  /** Set to false when closing by accident would lose something. */
  dismissible?: boolean;
  /** What gets the focus first, if it is not the title. Enter must do nothing there. */
  initialFocus?: RefObject<HTMLElement | null>;
  /** `top` keeps its place while what it lists gets shorter. */
  place?: 'middle' | 'top';
  /** Closing it loses nothing, so a press beside it does that, and it has a button. */
  light?: boolean;
}

/**
 * A modal with no default action. Focus starts on the title, so pressing Enter
 * right after it opens does nothing.
 */
export function Dialog({
  title,
  onClose,
  children,
  returnFocus,
  dismissible = true,
  initialFocus,
  place = 'middle',
  light = false,
}: DialogProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  /** A press that starts beside it. One that only ends there marked some text. */
  const beside = useRef(false);
  const titleId = useId();
  const target = useEffectEvent(() => returnFocus?.current);
  const start = useEffectEvent(() => initialFocus?.current ?? heading.current);

  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    element.showModal();
    start()?.focus();
    return () => {
      element.close();
      const next = target();
      if (!next?.isConnected) return;
      // A control in a title that stays in view would scroll the page to its top.
      next.focus({ preventScroll: true });
      if (document.activeElement !== next) {
        // It is hidden by now, such as a link in a menu that closed.
        document.querySelector<HTMLElement>('h1')?.focus();
        return;
      }
      const { top, bottom } = next.getBoundingClientRect();
      if (bottom <= 0 || top >= window.innerHeight) next.scrollIntoView({ block: 'nearest' });
    };
  }, []);

  return (
    <dialog
      ref={dialog}
      className="dialog"
      data-place={place}
      data-light={light}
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
      onPointerDown={(event) => {
        beside.current = light && isBeside(event.currentTarget, event);
      }}
      onClick={(event) => {
        if (beside.current && isBeside(event.currentTarget, event)) onClose();
        beside.current = false;
      }}
    >
      <h2 id={titleId} ref={heading} tabIndex={-1}>
        {title}
      </h2>
      {light ? (
        <Button tone="quiet" icon="close" label="hidden" onClick={onClose}>
          Close
        </Button>
      ) : null}
      {children}
      <AnnouncedHere />
    </dialog>
  );
}

/**
 * The button of a dialog that cannot be taken back. A dialog can open under the
 * pointer, so the second press of a double-click would confirm what nobody has read.
 * It looks the same from the start, because a button that changes by itself draws
 * the eye. One that is disabled for another reason shows that at once.
 */
export function ConfirmButton({ onClick, ...rest }: ComponentProps<typeof Button>) {
  const [ready, setReady] = useState(false);
  useEffect(() => {
    const timer = setTimeout(() => {
      setReady(true);
    }, DOUBLE_MS);
    return () => {
      clearTimeout(timer);
    };
  }, []);
  return (
    <Button
      {...rest}
      aria-disabled={ready ? undefined : true}
      data-soon={ready || rest.disabled || rest.busy ? undefined : true}
      onClick={(event) => {
        if (ready) onClick?.(event);
        else event.preventDefault();
      }}
    />
  );
}

/** The dialog also gets what is pressed on its backdrop. */
function isBeside(
  dialog: HTMLElement,
  { target, clientX: x, clientY: y }: { target: EventTarget; clientX: number; clientY: number },
): boolean {
  if (target !== dialog) return false;
  const { left, right, top, bottom } = dialog.getBoundingClientRect();
  return x < left || x > right || y < top || y > bottom;
}
