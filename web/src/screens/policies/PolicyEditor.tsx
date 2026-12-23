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
import { InputField, SelectField } from '../../components/Field.tsx';
import { ActionError, LoadError, Loading, Notice } from '../../components/Notice.tsx';
import { Page, Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { visible } from '../../components/visible.ts';
import { problemText } from '../../labels.ts';
import { lookup } from '../../lookup.ts';
import { useCache, useResource } from '../../resource.ts';
import { BackLink, navigate } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi } from '../../session.tsx';
import { fingerprint, localProblems, placeProblem, type PlacedProblem } from './diff.ts';
import { useDraftStore, type DraftIntent } from './drafts.ts';
import { PolicyChanges } from './PolicyChanges.tsx';
import { PublishDialog } from './PublishDialog.tsx';

interface Draft extends PolicyRule {
  /** Identifies the row while its ID is edited. Never sent. */
  key: string;
}

interface Preview {
  fingerprint: string;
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
    rules: drafts.map(({ id: ruleId, kind, agent_id, integration_id, tool, effect, reason }) => ({
      id: ruleId,
      kind,
      agent_id,
      integration_id,
      tool,
      effect,
      reason,
    })),
  };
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
  const [drafts, setDrafts] = useState(() => (saved ?? base.document).rules.map(draftOf));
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

  const document = useMemo(() => documentOf(base.document.id, drafts), [base.document.id, drafts]);
  const current = fingerprint(document);
  const changed = current !== fingerprint(base.document);
  const ready = preview?.result.valid === true && preview.fingerprint === current;
  const placed = problems?.list.map(placeProblem) ?? [];

  // Runs after the result is on the page and the dialog is gone. Until then a
  // dialog keeps the rest of the page from taking focus.
  useEffect(() => {
    if (results > 0) summary.current?.focus();
  }, [results]);

  function edit(next: Draft[]) {
    setDrafts(next);
    setProblems(null);
    setFailure(null);
    setLost(null);
    // Leaving the page must not lose the draft, so every change is kept.
    const edited = documentOf(base.document.id, next);
    if (fingerprint(edited) === fingerprint(base.document)) store.discard(base.revision, intent);
    else store.save({ revision: base.revision, intent, rules: edited.rules });
  }

  function discard() {
    edit(base.document.rules.map(draftOf));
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
    const local = localProblems(document);
    if (local.length > 0) {
      setPreview(null);
      setProblems({ source: 'form', list: local });
      showSummary();
      return;
    }
    setBusy('previewing');
    try {
      const result = await api.previewPolicy(document);
      setPreview({ fingerprint: current, result });
      setProblems(result.valid ? null : { source: 'server', list: result.problems });
      announce(result.valid ? 'Preview ready.' : 'Aegis rejected this policy.');
    } catch (error) {
      setPreview(null);
      const list = problemsOf(error);
      if (list.length > 0) setProblems({ source: 'server', list });
      else setFailure(error);
    } finally {
      setBusy(null);
      showSummary();
    }
  }

  function published(policy: Policy) {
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
      published(await api.publishPolicy(document, preview.result.compared_with.etag));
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
      const before = preview?.result.compared_with.etag;
      if (active.etag !== before && fingerprint(active.document) === current) {
        published(active);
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
        {problems ? <ProblemSummary problems={placed} drafts={drafts} /> : null}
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
          <PolicyChanges
            preview={preview.result}
            revision={preview.result.compared_with.revision}
          />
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
          <Button
            disabled={busy !== null || drafts.length >= 100}
            onClick={() => {
              edit([
                ...drafts,
                draftOf({
                  id: '',
                  kind: 'exact',
                  agent_id: '',
                  integration_id: integrations.length === 1 ? (integrations[0]?.uuid ?? '') : '',
                  tool: '',
                  effect: 'deny',
                  reason: '',
                }),
              ]);
            }}
          >
            Add rule
          </Button>
        }
      >
        {drafts.length === 0 ? (
          <Notice title="No rules">
            <p>Aegis denies every request when a policy has no rules.</p>
          </Notice>
        ) : (
          <ol className="rule-editor">
            {drafts.map((draft, index) => (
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
                  edit(drafts.map((each) => (each.key === draft.key ? next : each)));
                }}
                onRemove={() => {
                  edit(drafts.filter((each) => each.key !== draft.key));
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

const fieldNames: Record<string, string> = {
  id: 'ID',
  agent_id: 'agent',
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
};

function ProblemSummary({ problems, drafts }: { problems: PlacedProblem[]; drafts: Draft[] }) {
  return (
    <Notice tone="bad" title="This policy cannot be published yet" role="alert">
      <ul className="problem-list">
        {problems.map((problem) => {
          const rule = problem.rule === null ? undefined : drafts[problem.rule];
          return (
            <li key={`${problem.path}/${problem.code}`}>
              {problem.rule === null ? (
                (lookup(documentParts, problem.path) ?? <Code>{problem.path}</Code>)
              ) : (
                <>
                  Rule {problem.rule + 1}
                  {rule?.id ? (
                    <>
                      {' '}
                      (<Code>{rule.id}</Code>)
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
  const knownAgent = agents.some((agent) => agent.id === draft.agent_id);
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
          value={draft.agent_id}
          error={problem('agent_id')}
          onChange={(event) => {
            onChange({ ...draft, agent_id: event.target.value });
          }}
        >
          <option value="">Choose an agent</option>
          {knownAgent || draft.agent_id === '' ? null : (
            <option value={draft.agent_id}>
              {visible(base.labels.agents[draft.agent_id] ?? draft.agent_id)}
            </option>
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
