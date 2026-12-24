import { CHECK_MS } from '../../check.ts';
import { Icon } from '../../components/Icon.tsx';
import { LoadError, Loading, StaleNotice } from '../../components/Notice.tsx';
import { Page, PageState, Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { visible } from '../../components/visible.ts';
import type { PolicyList } from '../../api/types.ts';
import { useResource } from '../../resource.ts';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { DraftNotice } from './DraftNotice.tsx';
import { RuleTable } from './RuleTable.tsx';

/** The server lists no more revisions than this, the newest first. */
const LIST_LIMIT = 100;
/** How many rules in force the list shows before it leads to all of them. */
const RULE_LIMIT = 8;

export function PoliciesScreen() {
  const api = useApi();
  const me = useMe();
  const policies = useResource(
    'policies',
    (read) => api.policies(read),
    () => CHECK_MS,
  );
  const cut = (policies.data?.items.length ?? 0) >= LIST_LIMIT;
  return (
    <Page
      documentTitle="Policies"
      heading="Policies"
      note={<p>The rules for what agents may do. A published revision never changes.</p>}
      actions={
        me.roles.includes('operator') && policies.data ? (
          <Link
            className="button"
            data-tone="primary"
            to={`${paths.policy(policies.data.active_revision)}?mode=edit`}
          >
            Draft a new revision
          </Link>
        ) : null
      }
    >
      <StaleNotice of={policies} />
      <DraftNotice />
      {policies.data ? (
        <>
          <InForce key={policies.data.active_revision} revision={policies.data.active_revision} />
          <Section title="Revisions">
            <p className="muted">
              {cut
                ? `The newest ${String(LIST_LIMIT)} revisions. Older ones open by their address.`
                : 'Every published revision, newest first.'}
            </p>
            <PolicyTable list={policies.data} />
          </Section>
        </>
      ) : policies.error ? (
        <PageState>
          <LoadError error={policies.error} onRetry={() => void policies.refresh()} />
        </PageState>
      ) : (
        <PageState>
          <Loading what="policies" />
        </PageState>
      )}
    </Page>
  );
}

/** The rules that decide right now. A revision never changes, so one answer is enough. */
function InForce({ revision }: { revision: string }) {
  const api = useApi();
  const policy = useResource(`policy:${revision}`, (read) => api.policy(revision, read));
  const count = policy.data?.document.rules.length ?? 0;
  return (
    <div className="gate-view">
      <Section
        title={`Rules in force: ${visible(revision)}`}
        actions={
          count > RULE_LIMIT ? (
            <Link className="more" to={paths.policy(revision)}>
              All {count} rules
              <Icon name="more" />
            </Link>
          ) : null
        }
      >
        {policy.data ? (
          <RuleTable
            rules={policy.data.document.rules}
            labels={policy.data.labels}
            limit={RULE_LIMIT}
          />
        ) : policy.error ? (
          <LoadError error={policy.error} onRetry={() => void policy.refresh()} />
        ) : (
          <Loading what="the rules in force" />
        )}
      </Section>
    </div>
  );
}

function PolicyTable({ list }: { list: PolicyList }) {
  return (
    <table className="grid policies" role="table">
      <caption className="visually-hidden">Policy revisions, newest first</caption>
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" scope="col">
            Revision
          </th>
          <th role="columnheader" scope="col">
            Status
          </th>
          <th role="columnheader" scope="col">
            Published
          </th>
          <th role="columnheader" scope="col">
            Publisher
          </th>
          <th role="columnheader" scope="col" className="num">
            Rules
          </th>
          <th role="columnheader" scope="col">
            Digest
          </th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {list.items.map((policy) => (
          <tr key={policy.revision} role="row" data-active={policy.active}>
            <td role="cell" className="cell-name">
              <Link
                className="row-link"
                to={paths.policy(policy.revision)}
                focusKey={policy.revision}
              >
                <Text>{policy.revision}</Text>
              </Link>
            </td>
            <td role="cell" className="cell-status">
              {policy.active ? (
                <strong className="standing" data-active="true">
                  <Icon name="connected" />
                  Active
                </strong>
              ) : (
                'Replaced'
              )}
            </td>
            <td role="cell" className="cell-target">
              <span className="narrow-only">Published </span>
              <DateTime value={policy.published_at} />
            </td>
            <td role="cell" className="cell-owner">
              <Text>{policy.publisher}</Text>
            </td>
            <td role="cell" className="num cell-count">
              {policy.rule_count}
              <span className="narrow-only"> {policy.rule_count === 1 ? 'rule' : 'rules'}</span>
            </td>
            <td role="cell" className="cell-id">
              <Code>{policy.digest.slice(0, 16)}</Code>
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
