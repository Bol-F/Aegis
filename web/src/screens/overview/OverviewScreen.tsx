import { useId } from 'react';
import { describeError } from '../../api/errors.ts';
import { CHECK_MS, useCheck } from '../../check.ts';
import { useAnnounceChange } from '../../components/Announcer.tsx';
import { Crossing } from '../../components/Crossing.tsx';
import { useListFocus } from '../../components/focus.ts';
import { Icon } from '../../components/Icon.tsx';
import { LoadError, Loading, Notice } from '../../components/Notice.tsx';
import { OutcomeGlyph } from '../../components/Outcome.tsx';
import { Page, PageState } from '../../components/Page.tsx';
import { Text } from '../../components/Text.tsx';
import { ClockTime } from '../../components/Time.tsx';
import { TimeLeft } from '../../components/TimeLeft.tsx';
import { useConnection, useNow, useServerNow } from '../../connection.ts';
import { isLate, LATE } from '../../late.ts';
import type { LiveResource, ResourceState } from '../../resource.ts';
import { Link } from '../../router.tsx';
import { useUnknownEffects } from '../../UnknownWatch.tsx';
import { useApi, useMe } from '../../session.tsx';
import { age, utcClock } from '../../time.ts';
import { findNeeds, joinGaps, type Clear, type Need, type Overview } from './attention.ts';
import { FirstSteps } from './FirstSteps.tsx';
import { LatestCalls } from './LatestCalls.tsx';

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
  const { effects: unknown } = useUnknownEffects();
  const agents = useCheck('agents', 'agents', (read) => api.agents(read));
  // It only gives names to what is switched off, so nothing waits for it.
  const integrations = useCheck('integrations', 'integrations', (read) => api.integrations(read));

  const checks: Check[] = [
    { what: 'Dispatch, evidence and integrations', source: health },
    { what: 'Open reviews', source: reviews },
    { what: 'Unknown effects', source: unknown },
    { what: 'Credentials', source: agents },
  ];
  const isCurrent = (source: ResourceState<unknown>) => !source.error && !isLate(source, localNow);
  const failed = checks.filter(({ source }) => !isCurrent(source));
  const seen = findNeeds(
    {
      health: health.data,
      reviews: reviews.data,
      unknown: unknown.data,
      agents: agents.data,
      integrations: undefined,
    },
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
      integrations: isCurrent(integrations) ? integrations.data : undefined,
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
        <PageState>
          <Loading what="what needs a person" shape="cards" />
        </PageState>
      </Page>
    );
  }
  if (checks.every(({ source }) => source.data === undefined || source.data === null)) {
    return (
      <Page documentTitle="Overview" heading="Overview">
        <PageState>
          <LoadError
            error={failed[0]?.source.error}
            onRetry={() => {
              for (const { source } of failed) void source.refresh();
            }}
          />
        </PageState>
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
      note={
        times.length === 0 ? null : (
          <p>
            {seen.needs.length > 1 ? `Most urgent first. ${yours(seen.needs)}` : ''}Checked at{' '}
            {utcClock(Math.min(...times) + clockOffset)} UTC
            {failed.length > 0 ? '.' : `, and again every ${String(CHECK_MS / 1000)} seconds.`}
          </p>
        )
      }
    >
      {failed.length > 0 ? <NotChecked failed={failed} /> : null}
      {seen.needs.length > 0 ? (
        <ol className="open-items" {...place}>
          {seen.needs.map((need, index) => (
            <NeedItem key={need.key} need={need} old={!sure.has(need.key)} first={index === 0} />
          ))}
        </ol>
      ) : null}
      {seen.setup ? <FirstSteps setup={seen.setup} /> : null}
      <div className="focus-region" {...clearPlace}>
        {clear.length > 0 ? (
          <ClearList items={clear} alone={seen.needs.length === 0 && seen.setup === null} />
        ) : null}
      </div>
      <LatestCalls />
    </Page>
  );
}

/** Which of several lines are for this person, before they read them all. */
function yours(needs: Need[]): string {
  const count = needs.filter((need) => need.yours === true).length;
  if (count === 0 || count === needs.length) return '';
  return `You can settle ${String(count)} of them. `;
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
  return setup ? 'No agent has called yet' : 'Nothing needs a person';
}

function NotChecked({ failed }: { failed: Check[] }) {
  const now = useNow();
  const { clockOffset } = useConnection();
  const gaps = joinGaps(
    failed.map(({ what, source }) => ({
      what,
      cause: source.error ? describeError(source.error).title : LATE,
      loadedAt: source.loadedAt,
    })),
  );
  return (
    <Notice tone="warn" title="Something that needs a person may be missing here">
      <ul className="stack-tight">
        {gaps.map(({ what, cause, loadedAt }) => (
          <li key={what}>
            {what}: {cause}.{' '}
            {loadedAt === null
              ? 'Not checked yet.'
              : `Last checked at ${utcClock(loadedAt + clockOffset)} UTC, ${age(now - loadedAt)} ago.`}
          </li>
        ))}
      </ul>
    </Notice>
  );
}

/** One thing to do. The first one is the most urgent and gets the most room. */
function NeedItem({ need, old, first }: { need: Need; old: boolean; first: boolean }) {
  const id = useId();
  return (
    <li data-tone={need.tone}>
      <h2 id={`${id}title`}>
        {need.tone === 'alarm' ? <OutcomeGlyph form="unknown" /> : null}
        {need.tone === 'bad' ? <Icon name="alert" /> : null}
        {need.icon === undefined ? null : <Icon name={need.icon} />}
        {need.title}
      </h2>
      {/* Each of several requests has its own time below. */}
      {need.time === null || need.waiting !== undefined ? null : (
        <p className="open-item-time">
          <strong>
            {need.time.until === undefined ? (
              need.time.span
            ) : (
              <TimeLeft expiresAt={need.time.until} />
            )}
          </strong>{' '}
          {need.time.words}
        </p>
      )}
      <div className="open-item-text">
        <p>
          {need.warning === undefined ? null : <strong>{need.warning} </strong>}
          {need.text}
        </p>
        {old ? <p>This could not be checked again. It may be settled by now.</p> : null}
      </div>
      {need.waiting === undefined ? null : (
        <ul className="open-item-list" data-yours={need.yours}>
          {need.waiting.map(({ id: key, what, agent, until }) => (
            <li key={key}>
              <span className="open-item-what">{what}</span> <span>{agent}</span>{' '}
              <TimeLeft expiresAt={until} />
            </li>
          ))}
        </ul>
      )}
      {first && need.call !== undefined ? <WhereItIs call={need.call} /> : null}
      <p className="open-item-who">{need.who}</p>
      <Link
        to={need.to}
        className="button row-link"
        data-tone={first && need.yours === true ? 'primary' : 'plain'}
        focusKey={need.key}
        id={`${id}action`}
        aria-labelledby={`${id}action ${id}title`}
      >
        {need.action}
      </Link>
    </li>
  );
}

/** How far the call got, and since when nobody knows more. */
function WhereItIs({ call }: { call: NonNullable<Need['call']> }) {
  return (
    <Crossing track="unconfirmed" form="unknown">
      <p>
        <Text>{call.agent}</Text>{' '}
        <span>
          asked at <ClockTime value={call.created_at} />
        </span>
      </p>
      <p>
        May have been sent{' '}
        {call.dispatched_at === null ? null : (
          <span>
            after <ClockTime value={call.dispatched_at} /> UTC
          </span>
        )}
      </p>
      <p>
        <Text>{call.integration_id}</Text> <span>no reliable answer</span>
      </p>
    </Crossing>
  );
}

/** What was looked at and needs nobody. It is the whole answer if nothing does. */
function ClearList({ items, alone }: { items: Clear[]; alone: boolean }) {
  return (
    <section className="all-clear" data-alone={alone}>
      <h2 className={alone ? undefined : 'visually-hidden'}>Checked, and nothing to do</h2>
      <ul>
        {items.map((item) => (
          <li key={item.label}>
            <Icon name={item.icon} />
            <p>
              <Link to={item.to} focusKey={item.label}>
                {item.label}
              </Link>{' '}
              {item.text}
            </p>
          </li>
        ))}
      </ul>
    </section>
  );
}
