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

/** One polite live region for changes that must not move focus. */
export function Announcer({ children }: { children: ReactNode }) {
  const [message, setMessage] = useState({ text: '', turn: 0 });
  const announce = useCallback((text: string) => {
    setMessage((previous) => ({ text, turn: previous.turn + 1 }));
  }, []);
  return (
    <AnnounceContext value={announce}>
      {children}
      <div className="visually-hidden" role="status" aria-live="polite">
        {/* A new element makes a repeated message audible again. */}
        <span key={message.turn}>{message.text}</span>
      </div>
    </AnnounceContext>
  );
}

/** A modal dialog hides this region. Inside one, use a status of its own. */
export function useAnnounce(): (message: string) => void {
  return use(AnnounceContext);
}

/** Says the text once each time it changes. The first text is not a change. */
export function useAnnounceChange(text: string): void {
  const announce = useAnnounce();
  const known = useRef(text);
  useEffect(() => {
    if (known.current === text) return;
    known.current = text;
    announce(text);
  }, [announce, text]);
}
