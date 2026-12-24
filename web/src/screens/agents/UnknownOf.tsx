import { OutcomeGlyph } from '../../components/Outcome.tsx';
import { useUnknownEffects } from '../../UnknownWatch.tsx';

/** How many calls of an agent have an unknown effect. Nothing is said if none is known. */
export function UnknownOf({ agent }: { agent: string }) {
  const { data } = useUnknownEffects().effects;
  const count = data?.items.filter((call) => call.agent === agent).length ?? 0;
  if (count === 0) return null;
  return (
    <span className="unknown-of">
      <OutcomeGlyph form="unknown" />
      {count}
      {data?.has_more ? '+' : ''} unknown {count === 1 ? 'effect' : 'effects'}
    </span>
  );
}
