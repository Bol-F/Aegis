import { Button } from '../../components/Button.tsx';
import { Icon } from '../../components/Icon.tsx';
import { activeFilters, noFilters, type Filters } from './filters.ts';

/** What narrows the list, each with a way out. */
export function ActiveFilters({
  filters,
  onChange,
}: {
  filters: Filters;
  onChange: (next: Filters) => void;
}) {
  const active = activeFilters(filters);
  if (active.length === 0) return null;
  return (
    <div className="chips" role="group" aria-label="Active filters">
      {active.map(({ key, label, without }) => (
        <button
          key={key}
          type="button"
          className="chip"
          onClick={() => {
            onChange(without);
          }}
        >
          <span className="untrusted">{label}</span>
          <span className="visually-hidden">, remove</span>
          <Icon name="close" />
        </button>
      ))}
      <Button
        tone="quiet"
        onClick={() => {
          onChange(noFilters);
        }}
      >
        Reset filters
      </Button>
    </div>
  );
}
