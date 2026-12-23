import { useState, type SubmitEvent } from 'react';
import { flushSync } from 'react-dom';
import { Button } from '../../components/Button.tsx';
import { InputField, SelectField } from '../../components/Field.tsx';
import { focusFirstError, useLeavingFocus } from '../../components/focus.ts';
import { visible } from '../../components/visible.ts';
import { useResource } from '../../resource.ts';
import { Link } from '../../router.tsx';
import { canOpen, paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { fieldToUtc, utcToField } from '../../time.ts';
import type { FeedRow } from './feed.ts';
import { isCallId, ranges, type Filters } from './filters.ts';

interface FilterBarProps {
  id: string;
  filters: Filters;
  /** Labels seen in the feed complete the lists that a role may not read. */
  rows: FeedRow[];
  onChange: (next: Filters) => void;
}

function options(...sources: (string | null | undefined)[][]): string[] {
  const values = new Set(sources.flat().filter((value): value is string => Boolean(value)));
  return [...values].sort((a, b) => a.localeCompare(b));
}

export function FilterBar({ id, filters, rows, onChange }: FilterBarProps) {
  const api = useApi();
  const me = useMe();
  const agents = useResource('agents', (read) =>
    canOpen('agents', me) ? api.agents(read) : Promise.resolve([]),
  );
  const integrations = useResource('integrations', (read) =>
    canOpen('integrations', me) ? api.integrations(read) : Promise.resolve([]),
  );

  const agentNames = options(
    agents.data?.map((agent) => agent.name) ?? [],
    rows.map((row) => row.latest.agent),
    [filters.agent],
  );
  const toolNames = options(
    integrations.data?.flatMap((each) => each.tools.map((tool) => tool.name)) ?? [],
    rows.map((row) => row.latest.tool),
    [filters.tool],
  );

  return (
    <div className="filters" id={id} role="search" aria-label="Filter events">
      <CallSearch
        value={filters.callId}
        onSearch={(callId) => {
          onChange({ ...filters, callId });
        }}
      />
      <SelectField
        label="Agent"
        value={filters.agent}
        onChange={(event) => {
          onChange({ ...filters, agent: event.target.value });
        }}
      >
        <option value="">All agents</option>
        {agentNames.map((name) => (
          <option key={name} value={name}>
            {visible(name)}
          </option>
        ))}
      </SelectField>
      <SelectField
        label="Tool"
        value={filters.tool}
        onChange={(event) => {
          onChange({ ...filters, tool: event.target.value });
        }}
      >
        <option value="">All tools</option>
        {toolNames.map((name) => (
          <option key={name} value={name}>
            {visible(name)}
          </option>
        ))}
      </SelectField>
      <SelectField
        label="Decision"
        value={filters.decision}
        onChange={(event) => {
          onChange({ ...filters, decision: event.target.value });
        }}
      >
        <option value="">All decisions</option>
        <option value="deny">Deny</option>
        <option value="allow">Allow</option>
        <option value="require_approval">Review required</option>
      </SelectField>
      <SelectField
        label="Time"
        value={filters.range}
        onChange={(event) => {
          onChange({ ...filters, range: event.target.value as Filters['range'] });
        }}
      >
        <option value="">Any time</option>
        {Object.entries(ranges).map(([name, range]) => (
          <option key={name} value={name}>
            {range.label}
          </option>
        ))}
        <option value="custom">Choose times</option>
      </SelectField>
      {filters.range === 'custom' ? <CustomRange filters={filters} onChange={onChange} /> : null}
      {agents.error || integrations.error ? (
        <NotListed
          what={[agents.error ? 'agent' : null, integrations.error ? 'tool' : null]
            .filter((each) => each !== null)
            .join(' and ')}
          onRetry={() => {
            if (agents.error) void agents.refresh();
            if (integrations.error) void integrations.refresh();
          }}
        />
      ) : null}
      <p className="filters-note muted">
        Events say what happened, and when. To see which calls are in one state now, use{' '}
        <Link to={paths.calls('unknown')}>calls by state</Link>.
      </p>
    </div>
  );
}

/** Then the choices come from the loaded events, or from a list that was read earlier. */
function NotListed({ what, onRetry }: { what: string; onRetry: () => void }) {
  const region = useLeavingFocus<HTMLDivElement>();
  return (
    <div className="filters-note filters-failed" ref={region}>
      <p role="alert">Aegis could not list every {what}, so a choice may be missing.</p>
      <Button onClick={onRetry}>Try again</Button>
    </div>
  );
}

function CallSearch({ value, onSearch }: { value: string; onSearch: (id: string) => void }) {
  const [text, setText] = useState(value);
  const [error, setError] = useState<string | null>(null);

  // Follow the address when it changes by reset or by going back.
  const [applied, setApplied] = useState(value);
  if (applied !== value) {
    setApplied(value);
    setText(value);
    setError(null);
  }

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    const id = text.trim().toLowerCase();
    if (id !== '' && !isCallId(id)) {
      flushSync(() => {
        setError('Enter the full call ID. Short IDs are only for display.');
      });
      focusFirstError(event.currentTarget);
      return;
    }
    setError(null);
    onSearch(id);
  }

  return (
    <form className="call-search" onSubmit={submit} noValidate>
      <InputField
        label="Call ID"
        type="search"
        placeholder="Full ID"
        maxLength={64}
        value={text}
        error={error}
        onChange={(event) => {
          setText(event.target.value);
        }}
      />
      <Button type="submit">Find</Button>
    </form>
  );
}

const INCOMPLETE = 'Enter a complete date and time.';

interface TimeErrors {
  from?: string;
  to?: string;
}

function CustomRange({ filters, onChange }: Pick<FilterBarProps, 'filters' | 'onChange'>) {
  const [from, setFrom] = useState(utcToField(filters.from));
  const [to, setTo] = useState(utcToField(filters.to));
  const [errors, setErrors] = useState<TimeErrors>({});

  const address = `${filters.from}/${filters.to}`;
  const [applied, setApplied] = useState(address);
  if (applied !== address) {
    setApplied(address);
    setFrom(utcToField(filters.from));
    setTo(utcToField(filters.to));
    setErrors({});
  }

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    // For an incomplete entry the browser gives an empty value and says so here.
    const [fromBad, toBad] = [...event.currentTarget.querySelectorAll('input')].map(
      (field) => field.validity.badInput,
    );
    const start = from === '' ? '' : fieldToUtc(from);
    const end = to === '' ? '' : fieldToUtc(to);
    const found: TimeErrors = {};
    if (fromBad || start === null) found.from = INCOMPLETE;
    if (toBad || end === null) found.to = INCOMPLETE;
    else if (start && end && start >= end) found.to = 'The end must be later than the start.';
    if (start === null || end === null || found.from || found.to) {
      flushSync(() => {
        setErrors(found);
      });
      focusFirstError(event.currentTarget);
      return;
    }
    setErrors({});
    onChange({ ...filters, from: start, to: end });
  }

  return (
    <form className="time-range" onSubmit={submit} noValidate>
      <InputField
        label="From, UTC"
        type="datetime-local"
        value={from}
        error={errors.from}
        onChange={(event) => {
          setFrom(event.target.value);
        }}
      />
      <InputField
        label="To, UTC"
        type="datetime-local"
        value={to}
        error={errors.to}
        onChange={(event) => {
          setTo(event.target.value);
        }}
      />
      <Button type="submit">Apply times</Button>
    </form>
  );
}
