import { useState } from 'react';
import type { Policy, PolicyLabels, PolicyRule } from '../../api/types.ts';
import { CHECK_MS } from '../../check.ts';
import { useAnnounceChange } from '../../components/Announcer.tsx';
import { Decision } from '../../components/Decision.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { InputField, SelectField } from '../../components/Field.tsx';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Page, Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { visible } from '../../components/visible.ts';
import { useResource } from '../../resource.ts';
import { BackLink, Link, navigate, useLocation } from '../../router.tsx';
import { editorMode, paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { compareRules, type RuleChange } from './diff.ts';
import { DraftNotice } from './DraftNotice.tsx';
import { PolicyEditor } from './PolicyEditor.tsx';
import { findRules, ruleRows, rulesInWords } from './rules.ts';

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
          <LoadError error={policy.error} onRetry={() => void policy.refresh()} />
        ) : (
          <Loading what="this revision" />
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
      lead={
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
      <Section title="Rules">
        <p className="muted">
          Order does not matter. A deny beats a review, and a review beats an allow. Without a
          matching rule, Aegis denies.
        </p>
        <RuleTable key={data.revision} rules={data.document.rules} labels={data.labels} />
      </Section>
      <Comparison policy={data} />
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

function RuleTarget({ rule, labels }: { rule: PolicyRule; labels: PolicyLabels }) {
  return (
    <>
      <Text>{labels.agents[rule.agent_id] ?? rule.agent_id}</Text> using <Text>{rule.tool}</Text> on{' '}
      <Text>{labels.integrations[rule.integration_id] ?? rule.integration_id}</Text>
    </>
  );
}

/** A few rules are read at a glance. More need a way to find one. */
const FEW = 10;

function RuleTable({ rules, labels }: { rules: PolicyRule[]; labels: PolicyLabels }) {
  const [query, setQuery] = useState('');
  if (rules.length === 0) {
    return (
      <Notice title="This policy has no rules">
        <p>Aegis denies every request while it is active.</p>
      </Notice>
    );
  }
  const rows = ruleRows(rules, labels);
  const found = findRules(rows, query);
  return (
    <>
      <div className="rules-bar">
        <p>{rulesInWords(rows)}</p>
        {rules.length > FEW ? (
          <>
            <InputField
              label="Find rules"
              type="search"
              placeholder="Agent, tool, decision or reason"
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
              }}
            />
            <p role="status">
              {query.trim() === '' ? '' : `${String(found.length)} of ${String(rows.length)} shown`}
            </p>
          </>
        ) : null}
      </div>
      {found.length === 0 ? (
        <Notice title="No rule matches">
          <p>Every word must occur in the rule. Try fewer words.</p>
        </Notice>
      ) : (
        <table className="grid rules" role="table">
          <caption className="visually-hidden">Rules by agent</caption>
          <thead role="rowgroup">
            <tr role="row">
              <th role="columnheader" scope="col">
                Agent
              </th>
              <th role="columnheader" scope="col">
                Tool
              </th>
              <th role="columnheader" scope="col">
                Integration
              </th>
              <th role="columnheader" scope="col">
                Decision
              </th>
              <th role="columnheader" scope="col">
                Rule
              </th>
              <th role="columnheader" scope="col">
                Reason
              </th>
            </tr>
          </thead>
          <tbody role="rowgroup">
            {found.map(({ rule, agent, integration }, index) => (
              <tr
                key={rule.id}
                role="row"
                data-first={found[index - 1]?.rule.agent_id === rule.agent_id ? undefined : true}
              >
                <td role="cell" className="cell-name">
                  <Text>{agent}</Text>
                </td>
                <td role="cell" className="cell-tool">
                  <Text>{rule.tool}</Text>
                </td>
                <td role="cell" className="cell-target">
                  <Text>{integration}</Text>
                </td>
                <td role="cell" className="cell-status">
                  <Decision value={rule.effect} />
                </td>
                <td role="cell" className="cell-rule">
                  <Code>{rule.id}</Code>
                </td>
                <td role="cell" className="cell-owner">
                  <Code>{rule.reason}</Code>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </>
  );
}

/** Someone else can publish while this page is open, and then its button changes too. */
function Standing({ active }: { active: boolean }) {
  const text = active ? 'Active now.' : 'Replaced by a later revision.';
  useAnnounceChange(text);
  return <strong>{text}</strong>;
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
  const changes = compareRules(before.data.document, policy.document);
  if (changes.length === 0) {
    return <p className="muted">Both revisions have the same rules.</p>;
  }
  const list = (
    <ul className="rule-changes">
      {changes.map((change) => (
        <RuleChangeEntry key={change.id} change={change} labels={labels} />
      ))}
    </ul>
  );
  if (changes.length <= FEW) return list;
  const grants = changes.filter((change) => change.grants).length;
  return (
    <>
      <p>
        {changes.length} rules differ, and {grants} of them grant more than before.
      </p>
      <details className="disclosure">
        <summary>Show all {changes.length} changes</summary>
        {list}
      </details>
    </>
  );
}

const changeWords = { added: 'Added', removed: 'Removed', changed: 'Changed' };

function RuleChangeEntry({ change, labels }: { change: RuleChange; labels: PolicyLabels }) {
  return (
    <li data-kind={change.kind}>
      <p>
        <strong>{changeWords[change.kind]}</strong> <Code>{change.id}</Code>
        {change.grants ? <span className="badge">Grants more</span> : null}
        {change.kind === 'removed' && change.before?.effect === 'deny' ? (
          <span className="muted"> Another rule may now apply.</span>
        ) : null}
      </p>
      {change.before ? (
        <p className="rule-before">
          <span className="visually-hidden">Before: </span>
          <Decision value={change.before.effect} />{' '}
          <RuleTarget rule={change.before} labels={labels} />, <Code>{change.before.reason}</Code>
        </p>
      ) : null}
      {change.after ? (
        <p className="rule-after">
          <span className="visually-hidden">After: </span>
          <Decision value={change.after.effect} />{' '}
          <RuleTarget rule={change.after} labels={labels} />, <Code>{change.after.reason}</Code>
        </p>
      ) : null}
    </li>
  );
}
