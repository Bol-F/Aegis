import { useUnknownEffects } from '../UnknownWatch.tsx';
import { OutcomeGlyph } from './Outcome.tsx';
import { Text } from './Text.tsx';

/** How many calls of an agent have an unknown effect. Nothing is said if none is known. */
export function UnknownOf({ agent }: { agent: string }) {
  const { calls, more } = useUnknownEffects();
  const count = calls.filter((call) => call.agent === agent).length;
  if (count === 0) return null;
  return (
    <span className="unknown-of">
      <OutcomeGlyph form="unknown" />
      {count}
      {more ? '+' : ''} unknown {count === 1 ? 'effect' : 'effects'}
    </span>
  );
}

/** The same before someone lets this agent change more. */
export function UnknownBefore({ agent, call }: { agent: string; call: string }) {
  const { calls } = useUnknownEffects();
  const others = calls.filter((each) => each.agent === agent && each.call_id !== call);
  const [first] = others;
  if (!first) return null;
  return (
    <p className="unknown-of">
      <OutcomeGlyph form="unknown" />
      <span>
        {others.length === 1 ? (
          <>
            Its change to <Text>{first.resource}</Text> has an unknown effect.
          </>
        ) : (
          `${String(others.length)} of its changes have an unknown effect.`
        )}
      </span>
    </p>
  );
}
