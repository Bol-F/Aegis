import { useState, type ReactNode } from 'react';
import type { PolicyDocument, PolicyLabels } from '../../api/types.ts';
import { Decision } from '../../components/Decision.tsx';
import { InputField } from '../../components/Field.tsx';
import { BeforeGate, BehindGate, gateOf } from '../../components/Gate.tsx';
import { Notice } from '../../components/Notice.tsx';
import { Code, Sentence, Text } from '../../components/Text.tsx';
import { findRules, isKnown, ruleRows, rulesInWords, type RuleRow } from './rules.ts';

/** A few rules are read at a glance. More need a way to find one. */
const FEW = 10;

interface RuleTableProps {
  document: PolicyDocument;
  labels: PolicyLabels;
  /** Shows only this many rules, and no way to find others. */
  limit?: number;
}

export function RuleTable({ document, labels, limit }: RuleTableProps) {
  const { rules } = document;
  const [query, setQuery] = useState('');
  if (rules.length === 0) {
    return isKnown(document) ? (
      <Notice title="This policy has no rules">
        <p>Aegis denies every request while it is active.</p>
      </Notice>
    ) : (
      <UnknownVersion>
        It lists no rules, but it can say more than this page shows. Read the document, or use the
        console of the release that wrote it.
      </UnknownVersion>
    );
  }
  const rows = ruleRows(document, labels);
  const found = findRules(rows, query);
  return (
    <>
      {isKnown(document) ? null : (
        <UnknownVersion>
          The rules can say more than this table shows. Read the document, or use the console of the
          release that wrote it.
        </UnknownVersion>
      )}
      <div className="rules-bar">
        <p>{rulesInWords(rows)}</p>
        {limit === undefined && rules.length > FEW ? (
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
        <div className="sides">
          <table className="grid feed gates rules" role="table">
            <caption className="visually-hidden">Rules by agent</caption>
            <thead role="rowgroup">
              <tr role="row">
                <th role="columnheader" scope="col" className="cell-first">
                  Agent
                </th>
                <th role="columnheader" scope="col" className="cell-tool">
                  Tool
                </th>
                <th role="columnheader" scope="col" className="cell-rule">
                  <span className="rule-names">
                    <span>Rule</span> <span>Reason</span>
                  </span>
                </th>
                <th role="columnheader" scope="col" className="cell-gate">
                  Decision
                </th>
                <th role="columnheader" scope="col" className="cell-outcome">
                  Target
                </th>
              </tr>
            </thead>
            <tbody role="rowgroup">
              {found.slice(0, limit).map((row) => {
                const { rule, agent, members, integration, overruledBy } = row;
                const gate = overruledBy === null ? gateOf(rule.effect) : 'stopped';
                return (
                  <tr key={rule.id} role="row">
                    <td role="cell" className="cell-first">
                      <Text>{agent}</Text>
                      {members === null ? null : <Members names={members} />}
                    </td>
                    <td role="cell" className="cell-tool">
                      <Code>{rule.tool}</Code>
                    </td>
                    <td role="cell" className="cell-rule">
                      <span className="rule-names">
                        <Code>{rule.id}</Code> <Code>{rule.reason}</Code>
                      </span>
                      <When row={row} />
                      {overruledBy === null ? null : (
                        <span className="cell-note">
                          Never decides, because <Code>{overruledBy}</Code> is stricter
                        </span>
                      )}
                    </td>
                    <td role="cell" className="cell-gate">
                      <BeforeGate gate={gate}>
                        <Decision value={rule.effect} />
                      </BeforeGate>
                    </td>
                    <td role="cell" className="cell-outcome">
                      <BehindGate gate={gate} place>
                        <Text>{integration}</Text>
                      </BehindGate>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      <p className="muted gate-foot">
        Order does not matter. A deny beats a review, and a review beats an allow. Without a
        matching rule, Aegis denies. It also denies everything to a disabled agent.
      </p>
    </>
  );
}

/** Says that this page cannot tell what a policy permits. */
export function UnknownVersion({ children }: { children: ReactNode }) {
  return (
    <Notice title="This console does not know this version of the policy">
      <p>{children}</p>
    </Notice>
  );
}

/** When a rule applies. A list that was cut opens in its place. */
function When({ row: { when, whenInFull } }: { row: RuleRow }) {
  if (when === null) return null;
  if (when === whenInFull || whenInFull === null) {
    return (
      <span className="rule-when">
        <Sentence>{when}</Sentence>
      </span>
    );
  }
  return (
    <Cut
      className="rule-when"
      short={<Sentence>{when}</Sentence>}
      full={<Sentence>{whenInFull}</Sentence>}
    />
  );
}

const MEMBERS = 3;

/** The agents of a group. After the first ones the others open in their place. */
function Members({ names }: { names: string[] }) {
  const first = <Text>{names.slice(0, MEMBERS).join(', ')}</Text>;
  const more = names.length - MEMBERS;
  if (more <= 0) {
    return <span className="cell-note">{names.length === 0 ? 'No agent' : first}</span>;
  }
  return (
    <Cut
      className="cell-note"
      short={
        <>
          {first} and {more} more
        </>
      }
      full={<Text>{names.join(', ')}</Text>}
    />
  );
}

/** A list that is too long for a table, until someone asks for all of it. */
function Cut({
  className,
  short,
  full,
}: Record<'short' | 'full', ReactNode> & { className: string }) {
  return (
    <details className={`cut ${className}`}>
      <summary>
        <span className="cut-short">{short}</span>
        <span className="cut-full">{full}</span>
      </summary>
    </details>
  );
}
