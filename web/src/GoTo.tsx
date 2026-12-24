import {
  useEffect,
  useEffectEvent,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';
import { flushSync } from 'react-dom';
import { Dialog } from './components/Dialog.tsx';
import { Icon } from './components/Icon.tsx';
import { Code, Text } from './components/Text.tsx';
import { findPlaces, isPartOfId, type Place } from './places.ts';
import { useResource } from './resource.ts';
import { navigate } from './router.tsx';
import { canOpen } from './routes.ts';
import { useApi, useMe } from './session.tsx';

/** What the keyboard of this person has instead of Control. */
export const GO_TO_KEY = /Mac|iPhone|iPad/.test(navigator.userAgent) ? 'Cmd K' : 'Ctrl K';

/** The key by its letter, or by its place where the layout has no such letter. */
const isK = ({ key, code }: globalThis.KeyboardEvent) =>
  key.toLowerCase() === 'k' || (code === 'KeyK' && !/^[a-z]$/i.test(key));

/** Calls `open` for the shortcut, on every page, but never over another dialog. */
export function useGoToKey(open: () => void): void {
  const press = useEffectEvent((event: globalThis.KeyboardEvent) => {
    if (!isK(event) || !(event.ctrlKey || event.metaKey)) return;
    if (event.altKey || event.shiftKey) return;
    // The browser has a search of its own on these keys, and it leaves the page.
    event.preventDefault();
    if (event.repeat || document.querySelector('dialog[open]')) return;
    open();
  });
  useEffect(() => {
    document.addEventListener('keydown', press);
    return () => {
      document.removeEventListener('keydown', press);
    };
  }, []);
}

interface GoToProps {
  /** What had the focus before, which gets it back if nobody goes anywhere. */
  from: HTMLElement | null;
  onClose: () => void;
}

/** Goes to a page, an agent or a call by its name or ID. */
export function GoTo({ from, onClose }: GoToProps) {
  const me = useMe();
  const [query, setQuery] = useState('');
  /** The address of the chosen place, which can move while the names arrive. */
  const [chosen, setChosen] = useState<string | null>(null);
  const [openedAt] = useState(() => Date.now());
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const back = useRef(from);
  const base = useId();
  const named = canOpen('agents', me);
  const called = canOpen('call', me);
  const agents = useAgentNames(named);
  // Names from an earlier look may miss an agent, so they prove nothing is missing.
  const current = !named || (agents.loadedAt !== null && agents.loadedAt >= openedAt);
  const found = findPlaces(query, { me, agents: agents.data ?? [] });
  const typed = query.trim() !== '';
  const groups = [
    { name: 'Call', places: found.calls },
    { name: 'Pages', places: found.pages },
    { name: 'Agents', places: found.agents },
  ].filter(({ places }) => places.length > 0);
  const places = groups.flatMap((group) => group.places);
  const at = places.findIndex((place) => place.to === chosen);
  const first = places[0];
  // Without a word nothing is chosen, so Enter goes nowhere.
  if (typed && at < 0 && first) setChosen(first.to);
  const optionId = (place: Place) => `${base}${place.to}`;
  const what = called
    ? named
      ? 'Page, agent or call ID'
      : 'Page or call ID'
    : named
      ? 'Page or agent'
      : 'Page';

  // What the new words choose is the first line.
  useLayoutEffect(() => {
    if (list.current) list.current.scrollTop = 0;
  }, [query]);

  function go(place: Place) {
    // The page is not reachable for the focus while the dialog is open.
    flushSync(onClose);
    navigate(place.to);
  }

  function move(event: KeyboardEvent) {
    // Enter can also accept a word that is still being composed.
    if (event.nativeEvent.isComposing || places.length === 0) return;
    const step = event.key === 'ArrowDown' ? 1 : event.key === 'ArrowUp' ? -1 : 0;
    if (step !== 0) {
      event.preventDefault();
      const next = at === -1 && step === -1 ? places.length - 1 : at + step;
      const place = places[(next + places.length) % places.length];
      if (!place) return;
      setChosen(place.to);
      document.getElementById(optionId(place))?.scrollIntoView({ block: 'nearest' });
    } else if (event.key === 'Enter') {
      event.preventDefault();
      const place = places[at];
      if (place) go(place);
    }
  }

  return (
    <Dialog
      title="Go to"
      onClose={onClose}
      returnFocus={back}
      initialFocus={input}
      place="top"
      light
    >
      <div className="go-field">
        <Icon name="search" />
        <input
          ref={input}
          className="control"
          type="text"
          role="combobox"
          aria-label={what}
          aria-autocomplete="list"
          aria-expanded={places.length > 0}
          aria-controls={places.length > 0 ? base : undefined}
          aria-activedescendant={places[at] ? optionId(places[at]) : undefined}
          placeholder={what}
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          enterKeyHint="go"
          value={query}
          onChange={({ target }) => {
            setQuery(target.value);
            setChosen(null);
          }}
          onKeyDown={move}
        />
      </div>
      {places.length > 0 ? (
        <div
          ref={list}
          className="go-list"
          role="listbox"
          id={base}
          aria-label="Places"
          tabIndex={-1}
          // The field keeps the keyboard, whatever is pressed here.
          onMouseDown={(event) => {
            event.preventDefault();
          }}
        >
          {groups.map(({ name, places: members }) => (
            <div role="group" key={name} aria-label={name}>
              <p className="go-group" aria-hidden="true">
                {name}
              </p>
              {members.map((place) => (
                <div
                  key={place.to}
                  id={optionId(place)}
                  className="go-place"
                  role="option"
                  aria-selected={place.to === chosen}
                  onPointerMove={() => {
                    if (place.to !== chosen) setChosen(place.to);
                  }}
                  onClick={() => {
                    go(place);
                  }}
                >
                  <PlaceLine place={place} call={name === 'Call'} />
                </div>
              ))}
            </div>
          ))}
        </div>
      ) : null}
      <div className="go-said" role="status">
        {typed ? (
          <>
            {places.length > 0 ? (
              <p className="visually-hidden">
                {places.length} {places.length === 1 ? 'place' : 'places'}
              </p>
            ) : (
              <NoPlace call={called && isPartOfId(query)} sure={current} />
            )}
            {found.more > 0 ? (
              <p>
                {found.more} more {found.more === 1 ? 'agent has' : 'agents have'} this in the name.
              </p>
            ) : null}
            {current ? null : (
              <p>
                {agents.error
                  ? agents.data === undefined
                    ? 'Aegis could not list the agents. Everything else still works.'
                    : 'Aegis could not list the agents again. A new one may be missing here.'
                  : 'Loading the agents'}
              </p>
            )}
          </>
        ) : null}
      </div>
    </Dialog>
  );
}

function PlaceLine({ place, call }: { place: Place; call: boolean }) {
  return (
    <>
      <Icon name={place.icon} />
      <span className="go-name">
        {call ? <Code>{place.name}</Code> : <Text>{place.name}</Text>}
      </span>
      {place.agent ? (
        <span className="go-detail">
          {place.agent.status === 'disabled' ? 'Disabled, owned by ' : 'Owned by '}
          <Text>{place.agent.owner}</Text>
        </span>
      ) : null}
    </>
  );
}

function NoPlace({ call, sure }: { call: boolean; sure: boolean }) {
  if (call) {
    return <p>A call opens by its whole ID. Paste all 36 characters of it.</p>;
  }
  return sure ? <p>Nothing you can open has this name.</p> : null;
}

/** The names come from the list of agents, and only once somebody looks for one. */
function useAgentNames(allowed: boolean) {
  const api = useApi();
  return useResource(allowed ? 'agents' : 'no-agents', (read) =>
    allowed ? api.agents(read) : Promise.resolve([]),
  );
}
