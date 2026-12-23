import { useId } from 'react';
import { describeError } from '../../api/errors.ts';
import { CHECK_MS, useCheck } from '../../check.ts';
import { useAnnounceChange } from '../../components/Announcer.tsx';
import { useListFocus } from '../../components/focus.ts';
import { LoadError, Loading, Notice } from '../../components/Notice.tsx';
import { Page, Section } from '../../components/Page.tsx';
import { useConnection, useNow, useServerNow } from '../../connection.ts';
import { isLate, LATE } from '../../late.ts';
import type { LiveResource, ResourceState } from '../../resource.ts';
import { Link } from '../../router.tsx';
import { useApi, useMe } from '../../session.tsx';
import { age, utcClock } from '../../time.ts';
import { findNeeds, type Clear, type Need, type Overview } from './attention.ts';
import { FirstSteps } from './FirstSteps.tsx';

interface Check {
  /** What is missing when this fails. */
  what: string;
  source: ResourceState<unknown> & Pick<LiveResource<unknown>, 'refresh'>;
}

/** What needs a person now. It never says "nothing" about something it could not read. */
export function OverviewScreen() {
  const api = useApi();
  const me = useMe();
  const now = useServerNow();
  const localNow = useNow();
  const { clockOffset } = useConnection();
  const health = useCheck('health', 'health', (read) => api.health(read));
  // The number in the navigation asks for these all the time.
  const reviews = useCheck(
    'approvals',
    'approvals:open',
    (read) => api.approvals('open', read),
    null,
  );
  const unknown = useCheck('calls', 'calls:unknown:all', (read) =>
    api.calls({ state: 'unknown', order: 'oldest', limit: 100 }, read),
  );
  const agents = useCheck('agents', 'agents', (read) => api.agents(read));

  const checks: Check[] = [
    { what: 'Dispatch, evidence and integrations', source: health },
    { what: 'Open reviews', source: reviews },
    { what: 'Unknown effects', source: unknown },
    { what: 'Credentials', source: agents },
  ];
  const isCurrent = (source: ResourceState<unknown>) => !source.error && !isLate(source, localNow);
  const failed = checks.filter(({ source }) => !isCurrent(source));
  const seen = findNeeds(
    { health: health.data, reviews: reviews.data, unknown: unknown.data, agents: agents.data },
    me,
    now,
  );
  // An old answer may still name something to do. It proves nothing to be fine,
  // and what it names may be settled by now.
  const { clear, needs: confirmed } = findNeeds(
    {
      health: isCurrent(health) ? health.data : undefined,
      reviews: isCurrent(reviews) ? reviews.data : undefined,
      unknown: isCurrent(unknown) ? unknown.data : undefined,
      agents: isCurrent(agents) ? agents.data : undefined,
    },
    me,
    now,
  );
  const sure = new Set(confirmed.map((need) => need.key));
  const loading = checks.some(({ source }) => source.data === undefined && !source.error);
  const title = loading ? '' : headline(seen, failed.length > 0 ? sure : null);
  useAnnounceChange(title);
  const place = useListFocus();
  const clearPlace = useListFocus();

  if (loading) {
    return (
      <Page documentTitle="Overview" heading="Overview">
        <Loading what="what needs a person" />
      </Page>
    );
  }
  if (checks.every(({ source }) => source.data === undefined || source.data === null)) {
    return (
      <Page documentTitle="Overview" heading="Overview">
        <LoadError
          error={failed[0]?.source.error}
          onRetry={() => {
            for (const { source } of failed) void source.refresh();
          }}
        />
      </Page>
    );
  }

  const times = checks.flatMap(({ source }) =>
    !isCurrent(source) || source.data === null || source.loadedAt === null ? [] : [source.loadedAt],
  );
  return (
    <Page
      documentTitle="Overview"
      heading={title}
      lead={
        times.length === 0 ? null : (
          <p className="muted">
            {seen.needs.length > 1 ? 'Most urgent first. ' : ''}Checked at{' '}
            {utcClock(Math.min(...times) + clockOffset)} UTC
            {failed.length > 0 ? '.' : `, and again every ${String(CHECK_MS / 1000)} seconds.`}
          </p>
        )
      }
    >
      {failed.length > 0 ? <NotChecked failed={failed} /> : null}
      {seen.needs.length > 0 ? (
        <ol className="open-items" {...place}>
          {seen.needs.map((need) => (
            <NeedItem key={need.key} need={need} old={!sure.has(need.key)} />
          ))}
        </ol>
      ) : null}
      {seen.setup ? <FirstSteps setup={seen.setup} /> : null}
      <div className="focus-region" {...clearPlace}>
        {clear.length > 0 ? <ClearList items={clear} /> : null}
      </div>
    </Page>
  );
}

/** `sure` has the lines that a current answer names, if some answer is missing. */
function headline({ needs, more, setup }: Overview, sure: ReadonlySet<string> | null): string {
  const complete = sure === null;
  const count = needs.filter(({ key }) => complete || sure.has(key)).length;
  if (count > 0) {
    const things = count === 1 ? '1 thing needs a person' : `${String(count)} things need a person`;
    return complete && !more ? things : `At least ${things}`;
  }
  if (!complete) return 'Not everything could be checked';
  return setup ? 'No governed call yet' : 'Nothing needs a person';
}

function NotChecked({ failed }: { failed: Check[] }) {
  const now = useNow();
  const { clockOffset } = useConnection();
  return (
    <Notice tone="warn" title="Something that needs a person may be missing here">
      <ul className="stack-tight">
        {failed.map(({ what, source }) => (
          <li key={what}>
            {what}: {source.error ? describeError(source.error).title : LATE}.{' '}
            {source.loadedAt === null
              ? 'Not checked yet.'
              : `Last checked at ${utcClock(source.loadedAt + clockOffset)} UTC, ${age(now - source.loadedAt)} ago.`}
          </li>
        ))}
      </ul>
    </Notice>
  );
}

/** One line of the open items. The rail on its left carries the time. */
function NeedItem({ need, old }: { need: Need; old: boolean }) {
  const id = useId();
  return (
    <li data-tone={need.tone}>
      <p className="open-item-time">
        <strong>{need.time.span}</strong> {need.time.words}
      </p>
      <div className="open-item-body">
        <h2 id={`${id}title`}>{need.title}</h2>
        <p>{need.text}</p>
        {old ? <p>This could not be checked again. It may be settled by now.</p> : null}
        <p className="open-item-who">{need.who}</p>
      </div>
      <Link
        to={need.to}
        className="button row-link"
        focusKey={need.key}
        id={`${id}action`}
        aria-labelledby={`${id}action ${id}title`}
      >
        {need.action}
      </Link>
    </li>
  );
}

function ClearList({ items }: { items: Clear[] }) {
  return (
    <Section title="Checked, and nothing to do">
      <dl className="facts">
        {items.map((item) => (
          <div key={item.label} className="fact">
            <dt>
              <Link to={item.to} focusKey={item.label}>
                {item.label}
              </Link>
            </dt>
            <dd>{item.text}</dd>
          </div>
        ))}
      </dl>
    </Section>
  );
}
