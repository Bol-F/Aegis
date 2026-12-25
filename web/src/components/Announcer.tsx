import {
  createContext,
  use,
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react';

const AnnounceContext = createContext<(message: string) => void>(() => undefined);
const SpokenContext = createContext({ text: '', turn: 0 });

/** One polite live region for changes that must not move focus. */
export function Announcer({ children }: { children: ReactNode }) {
  const [message, setMessage] = useState({ text: '', turn: 0 });
  const said = useRef(0);
  const announce = useCallback((text: string) => {
    setMessage(({ text: before, turn }) => ({
      // One answer can change two things. Nothing is lost if both speak at once.
      text: turn === said.current ? text : `${before} ${text}`,
      turn: turn + 1,
    }));
  }, []);
  useEffect(() => {
    said.current = message.turn;
  }, [message]);
  return (
    <AnnounceContext value={announce}>
      <SpokenContext value={message}>{children}</SpokenContext>
      <div className="visually-hidden" role="status" aria-live="polite">
        {/* A new element makes a repeated message audible again. */}
        <span key={message.turn}>{message.text}</span>
      </div>
    </AnnounceContext>
  );
}

/**
 * A modal dialog hides the shared region from a screen reader. Inside one, this
 * says what is announced while it is open.
 */
export function AnnouncedHere() {
  const { text, turn } = use(SpokenContext);
  const [opened] = useState(turn);
  return (
    <div className="visually-hidden" aria-live="polite">
      {turn === opened ? null : <span key={turn}>{text}</span>}
    </div>
  );
}

export function useAnnounce(): (message: string) => void {
  return use(AnnounceContext);
}

/**
 * Says the text once each time it changes. The first text is not a change, and what
 * an open dialog says by itself is not said again.
 */
export function useAnnounceChange(text: string, saidByDialog = false): void {
  const announce = useAnnounce();
  const known = useRef(text);
  useEffect(() => {
    if (known.current === text) return;
    known.current = text;
    if (!saidByDialog) announce(text);
  }, [announce, text, saidByDialog]);
}
