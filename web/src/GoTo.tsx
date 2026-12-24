import { useEffect, useEffectEvent, useId, useRef, useState, type KeyboardEvent } from 'react';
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

/** Calls `open` for the shortcut, on every page, but never over another dialog. */
export function useGoToKey(open: () => void): void {
  const press = useEffectEvent((event: globalThis.KeyboardEvent) => {
    if (event.key.toLowerCase() !== 'k' || !(event.ctrlKey || event.metaKey)) return;
    if (event.altKey || event.shiftKey || event.repeat) return;
    if (document.querySelector('dialog[open]')) return;
    event.preventDefault();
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
  const [chosen, setChosen] = useState(-1);
  const input = useRef<HTMLInputElement>(null);
  const back = useRef(from);
  const base = useId();
  const named = canOpen('agents', me);
  const agents = useAgentNames(named);
  const found = findPlaces(query, { me, agents: agents.data ?? [] });
  const typed = query.trim() !== '';
  const groups = [
    { name: 'Call', places: found.calls },
    { name: 'Pages', places: found.pages },
    { name: 'Agents', places: found.agents },
  ].filter(({ places }) => places.length > 0);
  const places = groups.flatMap((group) => group.places);
  const at = Math.min(chosen, places.length - 1);
  const optionId = (index: number) => `${base}-${String(index)}`;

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
      const index = (next + places.length) % places.length;
      setChosen(index);
      document.getElementById(optionId(index))?.scrollIntoView({ block: 'nearest' });
    } else if (event.key === 'Enter') {
      event.preventDefault();
      const place = places[at];
      if (place) go(place);
    }
  }

  return (
    <Dialog title="Go to" onClose={onClose} returnFocus={back} initialFocus={input} place="top">
      <div className="go-field">
        <Icon name="search" />
        <input
          ref={input}
          className="control"
          type="text"
          role="combobox"
          aria-label={named ? 'Page, agent or call ID' : 'Page or call ID'}
          aria-autocomplete="list"
          aria-expanded={places.length > 0}
          aria-controls={places.length > 0 ? base : undefined}
          aria-activedescendant={at < 0 ? undefined : optionId(at)}
          placeholder={named ? 'Page, agent or call ID' : 'Page or call ID'}
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          enterKeyHint="go"
          value={query}
          onChange={({ target }) => {
            setQuery(target.value);
            // Without a word nothing is chosen, so Enter goes nowhere.
            setChosen(target.value.trim() === '' ? -1 : 0);
          }}
          onKeyDown={move}
        />
      </div>
      {places.length > 0 ? (
        <div className="go-list" role="listbox" id={base} aria-label="Places">
          {groups.map(({ name, places: members }) => (
            <div role="group" key={name} aria-label={name}>
              <p className="go-group" aria-hidden="true">
                {name}
              </p>
              {members.map((place) => {
                const index = places.indexOf(place);
                return (
                  <div
                    key={place.to}
                    id={optionId(index)}
                    className="go-place"
                    role="option"
                    aria-selected={index === at}
                    onPointerMove={() => {
                      if (index !== at) setChosen(index);
                    }}
                    onClick={() => {
                      go(place);
                    }}
                  >
                    <PlaceLine place={place} call={name === 'Call'} />
                  </div>
                );
              })}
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
              <NoPlace query={query} sure={!named || agents.data !== undefined} />
            )}
            {found.more > 0 ? (
              <p>
                {found.more} more {found.more === 1 ? 'agent has' : 'agents have'} this in the name.
              </p>
            ) : null}
            {named && agents.data === undefined ? (
              <p>
                {agents.error
                  ? 'Aegis could not list the agents. Pages and call IDs still work.'
                  : 'Loading the agents'}
              </p>
            ) : null}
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

function NoPlace({ query, sure }: { query: string; sure: boolean }) {
  if (isPartOfId(query)) {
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
