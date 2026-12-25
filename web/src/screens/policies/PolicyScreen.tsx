import type { Policy, PolicyDocument, PolicyLabels, PolicyRule } from '../../api/types.ts';
import { CHECK_MS } from '../../check.ts';
import { useAnnounceChange } from '../../components/Announcer.tsx';
import { Decision } from '../../components/Decision.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { SelectField } from '../../components/Field.tsx';
import { Icon } from '../../components/Icon.tsx';
import { LoadError, Loading, StaleNotice } from '../../components/Notice.tsx';
import { Page, PageState, Section } from '../../components/Page.tsx';
import { Code, Sentence, Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { visible } from '../../components/visible.ts';
import { useResource } from '../../resource.ts';
import { BackLink, Link, navigate, useLocation } from '../../router.tsx';
import { editorMode, paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import {
  compareGroups,
  compareRules,
  compareValues,
  type GroupChange,
  type RuleChange,
  THE_RESOURCE,
  type ValueChange,
} from './diff.ts';
import { DraftNotice } from './DraftNotice.tsx';
import { PolicyEditor } from './PolicyEditor.tsx';
import { RuleTable, UnknownVersion } from './RuleTable.tsx';
import { isKnown, whenInWords, whoIn } from './rules.ts';

export function PolicyScreen({ revision }: { revision: string }) {
  const api = useApi();
  const me = useMe();
  const { search } = useLocation();
  const mode = editorMode(search);
  const operator = me.roles.includes('operator');
  const editing = operator && mode !== null;
  // The rules never change, but another revision can become the active one.
  const policy = useResource(
    `policy:${revision}`,
    (read) => api.policy(revision, read),
    () => (editing ? null : CHECK_MS),
  );
  const back = <BackLink fallback={paths.policies()} />;
  const documentTitle = `Policy ${revision}`;

  if (!policy.data) {
    return (
      <Page
        documentTitle={documentTitle}
        back={back}
        heading={
          <>
            Policy <Text>{revision}</Text>
          </>
        }
      >
        {policy.error ? (
          <PageState>
            <LoadError error={policy.error} onRetry={() => void policy.refresh()} />
          </PageState>
        ) : (
          <PageState>
            <Loading what="this revision" />
          </PageState>
        )}
      </Page>
    );
  }

  if (editing) {
    return <PolicyEditor key={mode} base={policy.data} intent={mode} />;
  }

  const data = policy.data;
  return (
    <Page
      documentTitle={documentTitle}
      back={back}
      heading={
        <>
          Policy <Text>{data.revision}</Text>
        </>
      }
      note={
        <p>
          <Standing active={data.active} /> Published <DateTime value={data.published_at} /> by{' '}
          <Text>{data.publisher}</Text>.
        </p>
      }
      actions={
        operator ? (
          data.active ? (
            <Link
              className="button"
              data-tone="primary"
              to={`${paths.policy(data.revision)}?mode=edit`}
            >
              Draft a new revision
            </Link>
          ) : (
            <Link className="button" to={`${paths.policy(data.revision)}?mode=revert`}>
              Publish these rules again
            </Link>
          )
        ) : null
      }
    >
      <StaleNotice of={policy} />
      <DraftNotice revision={data.revision} />
      <Comparison policy={data} />
      <div className="gate-view">
        <Section title="Rules">
          <RuleTable key={data.revision} document={data.document} labels={data.labels} />
        </Section>
      </div>
      <Section title="Record">
        <Facts>
          <Fact label="Policy ID">
            <Code>{data.document.id}</Code>
          </Fact>
          <Fact label="Schema">
            <Code>{data.document.schema}</Code>
          </Fact>
          <Fact label="Digest">
            <Code>{data.digest}</Code>
          </Fact>
        </Facts>
        <details className="disclosure">
          <summary>Show the document</summary>
          <pre className="document" tabIndex={0} aria-label="Policy document">
            {JSON.stringify(data.document, null, 2).split('\n').map(visible).join('\n')}
          </pre>
        </details>
      </Section>
    </Page>
  );
}

/** A few changes are read at a glance. */
const FEW = 10;

/** Someone else can publish while this page is open, and then its button changes too. */
function Standing({ active }: { active: boolean }) {
  const text = active ? 'Active now.' : 'Replaced by a later revision.';
  useAnnounceChange(text);
  return (
    <strong className="standing" data-active={active}>
      <Icon name={active ? 'connected' : 'expired'} />
      {text}
    </strong>
  );
}

/** Aegis numbers the revisions from p1 on. `null` if there is none before. */
function revisionBefore(revision: string): string | null {
  const number = Number(/^p([1-9]\d*)$/.exec(revision)?.[1] ?? '1');
  return number > 1 ? `p${String(number - 1)}` : null;
}

/** Compares with the previous revision, or with another one that the address names. */
function Comparison({ policy }: { policy: Policy }) {
  const api = useApi();
  const { search } = useLocation();
  const list = useResource(
    'policies',
    (read) => api.policies(read),
    () => CHECK_MS,
  );
  const items = list.data?.items ?? [];
  // The list is cut, so the one before may exist without being in it.
  const previous = revisionBefore(policy.revision);
  const requested = new URLSearchParams(search).get('compare');
  const other = items.some((item) => item.revision === requested) ? requested : previous;

  if (list.error && !list.data) {
    return (
      <Section title="Changes">
        <LoadError error={list.error} onRetry={() => void list.refresh()} />
      </Section>
    );
  }
  if (!list.data) {
    return (
      <Section title="Changes">
        <Loading what="other revisions" />
      </Section>
    );
  }
  if (!other) {
    return (
      <Section title="Changes">
        <p className="muted">This is the first revision, so there is nothing to compare it with.</p>
      </Section>
    );
  }
  return (
    <Section
      title={`Changes from ${other}`}
      actions={
        items.length > 2 ? (
          <SelectField
            label="Compare with"
            value={other}
            onChange={(event) => {
              navigate(
                `${paths.policy(policy.revision)}?compare=${encodeURIComponent(event.target.value)}`,
                { replace: true },
              );
            }}
          >
            {items.some((item) => item.revision === other) ? null : (
              <option value={other}>{visible(other)}</option>
            )}
            {items
              .filter((item) => item.revision !== policy.revision)
              .map((item) => (
                <option key={item.revision} value={item.revision}>
                  {visible(item.revision)}
                  {item.active ? ' (active)' : ''}
                </option>
              ))}
          </SelectField>
        ) : null
      }
    >
      <ComparisonBody key={other} policy={policy} other={other} />
    </Section>
  );
}

function ComparisonBody({ policy, other }: { policy: Policy; other: string }) {
  const api = useApi();
  const before = useResource(`policy:${other}`, (read) => api.policy(other, read));
  if (!before.data) {
    return before.error ? (
      <LoadError error={before.error} onRetry={() => void before.refresh()} />
    ) : (
      <Loading what={other} />
    );
  }
  const labels: PolicyLabels = {
    agents: { ...before.data.labels.agents, ...policy.labels.agents },
    integrations: { ...before.data.labels.integrations, ...policy.labels.integrations },
  };
  const documents = { before: before.data.document, after: policy.document };
  const same = <p className="muted">Both revisions have the same rules.</p>;
  if (!isKnown(documents.before) || !isKnown(documents.after)) {
    return before.data.digest === policy.digest ? (
      same
    ) : (
      <UnknownVersion>
        One of the two documents can say more than this page can compare. Read both, or use the
        console of the release that wrote it.
      </UnknownVersion>
    );
  }
  const changes = compareRules(documents.before, documents.after);
  const groups = compareGroups(documents.before, documents.after);
  const count = changes.length + groups.length;
  if (count === 0) return same;
  const list = (
    <ul className="rule-changes">
      {groups.map((change) => (
        <GroupChangeEntry key={`group ${change.name}`} change={change} labels={labels} />
      ))}
      {changes.map((change) => (
        <RuleChangeEntry
          key={change.id}
          change={change}
          revision={policy.revision}
          documents={documents}
          labels={labels}
        />
      ))}
    </ul>
  );
  return (
    <>
      <p>{differencesInWords(changes, groups)}</p>
      {count <= FEW ? (
        list
      ) : (
        <details className="disclosure">
          <summary>Show all {count} changes</summary>
          {list}
        </details>
      )}
    </>
  );
}

function differencesInWords(changes: RuleChange[], groups: GroupChange[]): string {
  const differ = (count: number, what: string) =>
    count === 0 ? [] : [`${String(count)} ${what}${count === 1 ? ' differs' : 's differ'}.`];
  const grants = changes.filter((change) => change.grants).length;
  return [
    ...differ(groups.length, 'group'),
    ...differ(changes.length, 'rule'),
    // One of them can only be unknown if all are.
    groups.length > 0 || changes.some((change) => change.grants === null)
      ? 'Whether an agent may do more now depends on each request, so this list does not say it.'
      : grants === 0
        ? 'None grants more than before.'
        : `${String(grants)} ${grants === 1 ? 'grants' : 'grant'} more than before.`,
  ].join(' ');
}

const changeWords = { added: 'Added', removed: 'Removed', changed: 'Changed' };

interface RuleChangeEntryProps {
  change: RuleChange;
  /** What the change led to. It need not be the active one. */
  revision: string;
  documents: { before: PolicyDocument; after: PolicyDocument };
  labels: PolicyLabels;
}

function GroupChangeEntry({ change, labels }: { change: GroupChange; labels: PolicyLabels }) {
  const names = (ids: string[]) =>
    ids
      .map((id) => labels.agents[id] ?? id)
      .sort((a, b) => a.localeCompare(b, 'en'))
      .join(', ');
  return (
    <li data-kind={change.kind}>
      <p className="rule-change">
        <strong>{changeWords[change.kind]}</strong> group <Code>{change.name}</Code>
      </p>
      {change.left.length === 0 ? null : (
        <p className="rule-before">
          <span>Left</span>
          <Text>{names(change.left)}</Text>
        </p>
      )}
      {change.joined.length === 0 ? null : (
        <p className="rule-after">
          <span>Joined</span>
          <Text>{names(change.joined)}</Text>
        </p>
      )}
    </li>
  );
}

function RuleChangeEntry({ change, revision, documents, labels }: RuleChangeEntryProps) {
  return (
    <li data-kind={change.kind}>
      <p className="rule-change">
        <strong>{changeWords[change.kind]}</strong> <Code>{change.id}</Code>
        {change.grants !== null && change.kind === 'removed' && change.before?.effect === 'deny' ? (
          <span className="cell-note">
            {change.grants ? 'Another rule decides in ' : 'Still denied in '}
            {visible(revision)}.
          </span>
        ) : null}
      </p>
      {change.before ? (
        <p className="rule-before">
          <span>Before</span>
          <RuleLine rule={change.before} document={documents.before} labels={labels} />
        </p>
      ) : null}
      {change.after ? (
        <p className="rule-after">
          <span>After</span>
          <RuleLine rule={change.after} document={documents.after} labels={labels} />
        </p>
      ) : null}
      {compareValues(change.before, change.after).map((values) => (
        <ValueChangeEntry key={values.name} change={values} />
      ))}
      {change.grants ? <p className="rule-grants">Grants more</p> : null}
    </li>
  );
}

function ValueChangeEntry({ change: { name, added, removed } }: { change: ValueChange }) {
  const of = name === THE_RESOURCE ? '' : `${name}: `;
  return [
    ['rule-before', 'Removed', removed] as const,
    ['rule-after', 'Added', added] as const,
  ].map(([place, label, values]) =>
    values.length === 0 ? null : (
      <p key={label} className={`${place} rule-values`}>
        <span>{label}</span>
        <Sentence>{of + values.join(', ')}</Sentence>
      </p>
    ),
  );
}

interface RuleLineProps {
  rule: PolicyRule;
  document: PolicyDocument;
  labels: PolicyLabels;
}

function RuleLine({ rule, document, labels }: RuleLineProps) {
  const when = whenInWords(rule, document);
  return (
    <>
      <Decision value={rule.effect} />
      <span>
        <Text>{whoIn(rule, document, labels).agent}</Text> using <Code>{rule.tool}</Code> on{' '}
        <Text>{labels.integrations[rule.integration_id] ?? rule.integration_id}</Text>,{' '}
        <Code>{rule.reason}</Code>
        {when === null ? null : (
          <span className="cell-note">
            <Sentence>{when}</Sentence>
          </span>
        )}
      </span>
    </>
  );
}
