import { useEffect, useMemo, useRef, useState } from 'react';
import { isUncertain, problemsOf, statusOf } from '../../api/errors.ts';
import type {
  Agent,
  Decision as DecisionValue,
  Integration,
  Policy,
  PolicyDocument,
  PolicyPreview,
  PolicyRule,
  Problem,
} from '../../api/types.ts';
import { useAnnounce } from '../../components/Announcer.tsx';
import { Button } from '../../components/Button.tsx';
import { InputField, SelectField, TextAreaField } from '../../components/Field.tsx';
import { ActionError, LoadError, Loading, Notice } from '../../components/Notice.tsx';
import { Page, Section } from '../../components/Page.tsx';
import { Code, Sentence, Text } from '../../components/Text.tsx';
import { visible } from '../../components/visible.ts';
import { problemText } from '../../labels.ts';
import { lookup } from '../../lookup.ts';
import { useCache, useResource } from '../../resource.ts';
import { BackLink, navigate } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi } from '../../session.tsx';
import { idProblems, localProblems, placeProblem, type PlacedProblem } from './diff.ts';
import { useDraftStore, type DraftIntent, type SavedDraft } from './drafts.ts';
import { DryRun } from './DryRun.tsx';
import { PolicyChanges } from './PolicyChanges.tsx';
import { PublishDialog } from './PublishDialog.tsx';
import { asText, ruleIdsIn, syntaxProblem, WITH_CONDITIONS } from './text.ts';

interface Draft extends PolicyRule {
  /** Identifies the row while its ID is edited. Never sent. */
  key: string;
}

/** The rows of a form, or the whole document as text. A row cannot hold conditions. */
type Content = { form: 'rows'; drafts: Draft[] } | { form: 'text'; text: string };

interface Preview {
  /** The document as it was sent. */
  document: string;
  result: PolicyPreview;
}

type Problems = { source: 'form' | 'server'; list: Problem[] } | null;

interface PolicyEditorProps {
  base: Policy;
  intent: DraftIntent;
}

let nextKey = 0;
function draftOf(rule: PolicyRule): Draft {
  nextKey += 1;
  return { ...rule, key: String(nextKey) };
}

function documentOf(id: string, drafts: Draft[]): PolicyDocument {
  return {
    schema: 'policy/v1',
    id,
    rules: drafts.map(({ key: _key, ...rule }) => rule),
  };
}

function published(base: Policy): Content {
  return base.document.schema === 'policy/v1'
    ? { form: 'rows', drafts: base.document.rules.map(draftOf) }
    : { form: 'text', text: asText(base.document) };
}

function restore(saved: SavedDraft): Content {
  return typeof saved.content === 'string'
    ? { form: 'text', text: saved.content }
    : { form: 'rows', drafts: saved.content.map(draftOf) };
}

export function PolicyEditor({ base, intent }: PolicyEditorProps) {
  const api = useApi();
  const agents = useResource('agents', (read) => api.agents(read));
  const integrations = useResource('integrations', (read) => api.integrations(read));
  const failed = agents.error ?? integrations.error;
  return (
    <Page
      documentTitle="Draft policy"
      back={<BackLink fallback={paths.policy(base.revision)} />}
      heading={
        intent === 'revert' ? (
          <>
            Publish the rules of <Text>{base.revision}</Text> again
          </>
        ) : (
          <>
            Draft from <Text>{base.revision}</Text>
          </>
        )
      }
      lead={
        <p>
          {intent === 'revert'
            ? 'This creates a new revision. It does not remove anything from the history.'
            : 'Change the rules, preview what they do, then publish them as a new revision.'}
        </p>
      }
    >
      {agents.data && integrations.data ? (
        <EditorForm
          base={base}
          intent={intent}
          agents={agents.data}
          integrations={integrations.data}
        />
      ) : failed ? (
        <LoadError
          error={failed}
          onRetry={() => {
            void agents.refresh();
            void integrations.refresh();
          }}
        />
      ) : (
        <Loading what="agents and tools" />
      )}
    </Page>
  );
}

interface EditorFormProps {
  base: Policy;
  intent: DraftIntent;
  agents: Agent[];
  integrations: Integration[];
}

function EditorForm({ base, intent, agents, integrations }: EditorFormProps) {
  const api = useApi();
  const cache = useCache();
  const announce = useAnnounce();
  const store = useDraftStore();
  const [saved] = useState(() => store.find(base.revision, intent));
  const [restored, setRestored] = useState(saved !== undefined);
  const [content, setContent] = useState(() => (saved ? restore(saved) : published(base)));
  const [malformed, setMalformed] = useState<string | null>(null);
  const [problems, setProblems] = useState<Problems>(null);
  const [preview, setPreview] = useState<Preview | null>(null);
  const [busy, setBusy] = useState<'previewing' | 'publishing' | null>(null);
  const [confirming, setConfirming] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [overtaken, setOvertaken] = useState(false);
  const [lost, setLost] = useState<'not active' | 'not checked' | null>(null);
  /** Counts the results that the person should read next. */
  const [results, setResults] = useState(0);
  const publishButton = useRef<HTMLButtonElement>(null);
  const summary = useRef<HTMLDivElement>(null);
  const rulesHeading = useRef<HTMLHeadingElement>(null);

  /** What Aegis receives, to the character. A preview is worth nothing for another one. */
  const sent = (next: Content) =>
    next.form === 'text' ? next.text : JSON.stringify(documentOf(base.document.id, next.drafts));
  const original = useMemo(() => published(base), [base]);
  const current = sent(content);
  const changed = current !== sent(original);
  const ready = preview?.result.valid === true && preview.document === current;
  const placed = problems?.list.map(placeProblem) ?? [];
  const ids =
    content.form === 'text' ? ruleIdsIn(content.text) : content.drafts.map((draft) => draft.id);

  // Runs after the result is on the page and the dialog is gone. Until then a
  // dialog keeps the rest of the page from taking focus.
  useEffect(() => {
    if (results > 0) summary.current?.focus();
  }, [results]);

  function edit(next: Content) {
    setContent(next);
    setMalformed(null);
    setProblems(null);
    setFailure(null);
    setLost(null);
    // Leaving the page must not lose the draft, so every change is kept.
    if (sent(next) === sent(original)) store.discard(base.revision, intent);
    else {
      const kept =
        next.form === 'text' ? next.text : documentOf(base.document.id, next.drafts).rules;
      store.save({ revision: base.revision, intent, content: kept });
    }
  }

  const rows = (drafts: Draft[]) => {
    edit({ form: 'rows', drafts });
  };

  /** Conditions, limits and groups need the newer version, and that needs the text. */
  function writeAsText(drafts: Draft[]) {
    const document = documentOf(base.document.id, drafts);
    edit({
      form: 'text',
      text: asText({ ...document, schema: WITH_CONDITIONS }),
    });
    announce('The rules are text now.');
    rulesHeading.current?.focus();
  }

  function discard() {
    edit(original);
    setPreview(null);
    setOvertaken(false);
    setRestored(false);
    announce('Draft discarded.');
    rulesHeading.current?.focus();
  }

  function showSummary() {
    setResults((count) => count + 1);
  }

  async function runPreview() {
    setFailure(null);
    setOvertaken(false);
    setLost(null);
    if (content.form === 'text') {
      const problem = syntaxProblem(content.text);
      setMalformed(problem);
      if (problem !== null) {
        setPreview(null);
        setProblems(null);
        showSummary();
        return;
      }
    }
    const local =
      content.form === 'rows' ? localProblems(documentOf(base.document.id, content.drafts)) : [];
    if (local.length > 0) {
      setPreview(null);
      setProblems({ source: 'form', list: local });
      showSummary();
      return;
    }
    setBusy('previewing');
    try {
      const result = await api.previewPolicy(current);
      setPreview({ document: current, result });
      setProblems(result.valid ? null : { source: 'server', list: result.problems });
      announce(result.valid ? 'Preview ready.' : 'Aegis rejected this policy.');
    } catch (error) {
      setPreview(null);
      const list = problemsOf(error);
      if (list.length > 0) setProblems({ source: 'server', list });
      else if (content.form === 'text' && statusOf(error) === 400) {
        const ids = idProblems(content.text);
        setProblems(ids.length > 0 ? { source: 'form', list: ids } : null);
        setMalformed(
          ids.length > 0
            ? null
            : 'Aegis could not read it. A name is unknown or occurs twice, or a value has another type than Aegis expects.',
        );
      } else setFailure(error);
    } finally {
      setBusy(null);
      showSummary();
    }
  }

  function leave(policy: Policy) {
    store.discard(base.revision, intent);
    cache.drop('policies');
    cache.drop(`policy:${preview?.result.compared_with.revision ?? ''}`);
    cache.drop('agents');
    announce(`Published as ${policy.revision}.`);
    navigate(paths.policy(policy.revision), { replace: true });
  }

  async function publish() {
    if (!preview) return;
    setBusy('publishing');
    try {
      // The tag of the compared policy. If another one became active since, the
      // server refuses, because the preview would no longer be true.
      leave(await api.publishPolicy(current, preview.result.compared_with.etag));
    } catch (error) {
      setConfirming(false);
      if (isUncertain(error)) await findOut();
      else if (statusOf(error) === 412) {
        setPreview(null);
        setOvertaken(true);
      } else if (problemsOf(error).length > 0) {
        setPreview(null);
        setProblems({ source: 'server', list: problemsOf(error) });
      } else setFailure(error);
      showSummary();
    } finally {
      setBusy(null);
    }
  }

  /** After a lost answer, looks at the active policy instead of sending again. */
  async function findOut() {
    try {
      const active = await api.activePolicy();
      const { compared_with: before, digest } = preview?.result ?? {};
      if (active.etag !== before?.etag && active.digest === digest) {
        leave(active);
        return;
      }
      setLost('not active');
    } catch {
      setLost('not checked');
    }
    setPreview(null);
  }

  return (
    <>
      <div ref={summary} tabIndex={-1} className="editor-summary">
        {malformed === null ? null : (
          <Notice tone="bad" title="This document cannot be read" role="alert">
            <p>{malformed}</p>
          </Notice>
        )}
        {problems ? (
          <ProblemSummary
            tone="bad"
            title="This policy cannot be published yet"
            problems={placed}
            ids={ids}
          />
        ) : null}
        {failure ? <ActionError error={failure} /> : null}
        {overtaken ? (
          <Notice tone="warn" title="Another policy was published first" role="alert">
            <p>
              A newer revision is active now, so your preview no longer applies. Your draft is still
              here. Preview it again.
            </p>
          </Notice>
        ) : null}
        {lost ? (
          <Notice tone="warn" title="The answer was lost" role="alert">
            <p>
              {lost === 'not active'
                ? 'Aegis does not show your draft as active. It may still arrive.'
                : 'Your draft may be active now, and that could not be checked.'}{' '}
              Look at the list of policies before you publish again.
            </p>
          </Notice>
        ) : null}
        {ready ? (
          <>
            {preview.result.warnings.length > 0 ? (
              <ProblemSummary
                tone="warn"
                title="Some rules have no effect"
                problems={preview.result.warnings.map(placeProblem)}
                ids={ids}
              />
            ) : null}
            <PolicyChanges
              preview={preview.result}
              revision={preview.result.compared_with.revision}
            />
            <DryRun key={current} document={current} />
          </>
        ) : null}
      </div>
      {restored && changed ? (
        <Notice tone="warn" title="This is your unpublished draft">
          <p>
            You changed these rules earlier and did not publish them. This tab keeps them until you
            sign out or reload.
          </p>
          <Button disabled={busy !== null} onClick={discard}>
            Discard the draft
          </Button>
        </Notice>
      ) : null}
      <Section
        title="Rules"
        headingRef={rulesHeading}
        actions={
          content.form === 'text' ? null : (
            <>
              <Button
                tone="quiet"
                disabled={busy !== null}
                onClick={() => {
                  writeAsText(content.drafts);
                }}
              >
                Add conditions or limits as text
              </Button>
              <Button
                disabled={busy !== null || content.drafts.length >= 100}
                onClick={() => {
                  rows([
                    ...content.drafts,
                    draftOf({
                      id: '',
                      kind: 'exact',
                      agent_id: '',
                      integration_id:
                        integrations.length === 1 ? (integrations[0]?.uuid ?? '') : '',
                      tool: '',
                      effect: 'deny',
                      reason: '',
                    }),
                  ]);
                }}
              >
                Add rule
              </Button>
            </>
          )
        }
      >
        {content.form === 'text' ? (
          <DocumentText
            text={content.text}
            problem={malformed}
            disabled={busy !== null}
            agents={agents}
            integrations={integrations}
            onChange={(text) => {
              edit({ form: 'text', text });
            }}
          />
        ) : content.drafts.length === 0 ? (
          <Notice title="No rules">
            <p>Aegis denies every request when a policy has no rules.</p>
          </Notice>
        ) : (
          <ol className="rule-editor">
            {content.drafts.map((draft, index) => (
              <RuleEditor
                key={draft.key}
                draft={draft}
                index={index}
                base={base}
                agents={agents}
                integrations={integrations}
                problems={placed.filter((problem) => problem.rule === index)}
                disabled={busy !== null}
                onChange={(next) => {
                  rows(content.drafts.map((each) => (each.key === draft.key ? next : each)));
                }}
                onRemove={() => {
                  rows(content.drafts.filter((each) => each.key !== draft.key));
                  announce('Rule removed from the draft.');
                }}
              />
            ))}
          </ol>
        )}
      </Section>
      <div className="editor-actions">
        <Button
          tone={ready ? 'plain' : 'primary'}
          busy={busy === 'previewing'}
          disabled={busy !== null}
          onClick={() => void runPreview()}
        >
          {busy === 'previewing' ? 'Previewing' : 'Preview changes'}
        </Button>
        <Button
          ref={publishButton}
          tone={ready ? 'primary' : 'plain'}
          disabled={!ready || busy !== null}
          onClick={() => {
            setFailure(null);
            setConfirming(true);
          }}
        >
          Publish
        </Button>
        {ready ? null : <p className="muted">Preview the current draft before you publish it.</p>}
      </div>
      {confirming && preview ? (
        <PublishDialog
          changes={preview.result.changes}
          active={preview.result.compared_with.revision}
          busy={busy === 'publishing'}
          returnFocus={publishButton}
          onCancel={() => {
            setConfirming(false);
          }}
          onConfirm={() => void publish()}
        />
      ) : null}
    </>
  );
}

interface DocumentTextProps {
  text: string;
  problem: string | null;
  disabled: boolean;
  agents: Agent[];
  integrations: Integration[];
  onChange: (text: string) => void;
}

/** Two rules that the form cannot hold. */
const EXAMPLE = `"groups": { "triage": ["AGENT_ID"] },
"rules": [
  {
    "id": "assigned-incidents", "kind": "conditional@1", "effect": "allow",
    "agent_group": "triage", "integration_id": "INTEGRATION_ID", "tool": "incident.get",
    "params": { "resource": { "in": ["INC-1042", "INC-1043"] } },
    "reason": "assigned_incidents"
  },
  {
    "id": "hourly-reads", "kind": "limit@1", "effect": "deny",
    "agent_group": "triage", "integration_id": "INTEGRATION_ID", "tool": "incident.get",
    "params": { "calls": 20, "per": "hour" },
    "reason": "hourly_reads"
  }
]`;

function DocumentText({
  text,
  problem,
  disabled,
  agents,
  integrations,
  onChange,
}: DocumentTextProps) {
  return (
    <div className="document-editor">
      <TextAreaField
        label="Policy document"
        hint="A rule names one agent or one group. It can have conditions on the resource and on arguments, or a limit for each agent."
        rows={24}
        wrap="off"
        disabled={disabled}
        value={text}
        error={problem ?? undefined}
        onChange={(event) => {
          onChange(event.target.value);
        }}
      />
      <details className="disclosure">
        <summary>Show an example of conditions and a limit</summary>
        <pre className="document" tabIndex={0} aria-label="Example rules">
          {EXAMPLE}
        </pre>
      </details>
      <details className="disclosure">
        <summary>Show the IDs of agents and integrations</summary>
        <dl className="known-ids">
          {agents.map((agent) => (
            <div key={agent.id}>
              <dt>
                <Text>{agent.name}</Text>
              </dt>
              <dd>
                <Code>{agent.id}</Code>
              </dd>
            </div>
          ))}
          {integrations.map((integration) => (
            <div key={integration.uuid}>
              <dt>
                <Text>{integration.id}</Text>
              </dt>
              <dd>
                <Code>{integration.uuid}</Code>
                <span className="cell-note">
                  {integration.tools.length === 0 ? (
                    'Offers no tool'
                  ) : (
                    <Sentence>{integration.tools.map((tool) => tool.name).join(', ')}</Sentence>
                  )}
                </span>
              </dd>
            </div>
          ))}
        </dl>
      </details>
    </div>
  );
}

const fieldNames: Record<string, string> = {
  id: 'ID',
  agent_id: 'agent',
  agent_group: 'group',
  kind: 'kind',
  params: 'params',
  integration_id: 'integration',
  tool: 'tool',
  effect: 'decision',
  reason: 'reason',
};

/** The parts of a policy that belong to no rule. */
const documentParts: Record<string, string> = {
  schema: 'Schema',
  id: 'Policy ID',
  rules: 'List of rules',
  groups: 'Groups',
  document: 'Document',
};

interface ProblemSummaryProps {
  tone: 'bad' | 'warn';
  title: string;
  problems: PlacedProblem[];
  ids: string[];
}

function ProblemSummary({ tone, title, problems, ids }: ProblemSummaryProps) {
  return (
    <Notice tone={tone} title={title} role="alert">
      <ul className="problem-list">
        {problems.map((problem) => {
          const id = problem.rule === null ? undefined : ids[problem.rule];
          return (
            <li key={`${problem.path}/${problem.code}`}>
              {problem.rule === null ? (
                (lookup(documentParts, problem.path) ?? <Code>{problem.path}</Code>)
              ) : (
                <>
                  Rule {problem.rule + 1}
                  {id ? (
                    <>
                      {' '}
                      (<Code>{id}</Code>)
                    </>
                  ) : null}
                  {problem.field === null
                    ? ''
                    : `, ${lookup(fieldNames, problem.field) ?? visible(problem.field)}`}
                </>
              )}
              : {problemText(problem.code)}
            </li>
          );
        })}
      </ul>
    </Notice>
  );
}

interface RuleEditorProps {
  draft: Draft;
  index: number;
  base: Policy;
  agents: Agent[];
  integrations: Integration[];
  problems: PlacedProblem[];
  disabled: boolean;
  onChange: (next: Draft) => void;
  onRemove: () => void;
}

function RuleEditor({
  draft,
  index,
  base,
  agents,
  integrations,
  problems,
  disabled,
  onChange,
  onRemove,
}: RuleEditorProps) {
  const integration = integrations.find((each) => each.uuid === draft.integration_id);
  const tool = integration?.tools.find((each) => each.name === draft.tool);
  const agentId = draft.agent_id ?? '';
  const knownAgent = agents.some((agent) => agent.id === agentId);
  const name = `Rule ${String(index + 1)}`;

  function problem(field: string): string | null {
    const found = problems.find((each) => each.field === field);
    return found ? problemText(found.code) : null;
  }

  return (
    <li>
      <fieldset disabled={disabled}>
        <legend>
          {name}
          {draft.id === '' ? '' : `, ${visible(draft.id)}`}
        </legend>
        <InputField
          label="Rule ID"
          maxLength={63}
          value={draft.id}
          error={problem('id')}
          onChange={(event) => {
            onChange({ ...draft, id: event.target.value });
          }}
        />
        <SelectField
          label="Agent"
          value={agentId}
          error={problem('agent_id')}
          onChange={(event) => {
            onChange({ ...draft, agent_id: event.target.value });
          }}
        >
          <option value="">Choose an agent</option>
          {knownAgent || agentId === '' ? null : (
            <option value={agentId}>{visible(base.labels.agents[agentId] ?? agentId)}</option>
          )}
          {agents.map((agent) => (
            <option key={agent.id} value={agent.id}>
              {visible(agent.name)}
              {agent.status === 'disabled' ? ' (disabled)' : ''}
            </option>
          ))}
        </SelectField>
        <SelectField
          label="Integration"
          value={draft.integration_id}
          error={problem('integration_id')}
          onChange={(event) => {
            onChange({ ...draft, integration_id: event.target.value, tool: '' });
          }}
        >
          <option value="">Choose an integration</option>
          {integration || draft.integration_id === '' ? null : (
            <option value={draft.integration_id}>
              {visible(base.labels.integrations[draft.integration_id] ?? draft.integration_id)}
            </option>
          )}
          {integrations.map((each) => (
            <option key={each.uuid} value={each.uuid}>
              {visible(each.id)}
            </option>
          ))}
        </SelectField>
        <SelectField
          label="Tool"
          value={draft.tool}
          error={problem('tool')}
          onChange={(event) => {
            onChange({ ...draft, tool: event.target.value });
          }}
        >
          <option value="">Choose a tool</option>
          {tool || draft.tool === '' ? null : (
            <option value={draft.tool}>{visible(draft.tool)}</option>
          )}
          {integration?.tools.map((each) => (
            <option key={each.name} value={each.name}>
              {visible(each.name)}
            </option>
          ))}
        </SelectField>
        <SelectField
          label="Decision"
          value={draft.effect}
          error={problem('effect')}
          onChange={(event) => {
            onChange({ ...draft, effect: event.target.value as DecisionValue });
          }}
        >
          <option value="deny">Deny</option>
          <option value="require_approval">Require a review</option>
          <option value="allow">Allow</option>
        </SelectField>
        <InputField
          label="Reason code"
          maxLength={63}
          value={draft.reason}
          error={problem('reason')}
          onChange={(event) => {
            onChange({ ...draft, reason: event.target.value });
          }}
        />
        <div className="rule-remove">
          <Button onClick={onRemove} aria-label={`Remove ${name.toLowerCase()}`}>
            Remove
          </Button>
        </div>
      </fieldset>
    </li>
  );
}
