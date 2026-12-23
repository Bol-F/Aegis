import { Button } from '../../components/Button.tsx';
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
          {/* A drawing stays visible where the system chooses the colors. */}
          <svg className="chip-cross" viewBox="0 0 10 10" aria-hidden="true" focusable="false">
            <path d="M1 1l8 8M9 1l-8 8" />
          </svg>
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
