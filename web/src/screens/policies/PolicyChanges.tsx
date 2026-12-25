import type { PolicyChange, PolicyPreview } from '../../api/types.ts';
import { Decision } from '../../components/Decision.tsx';
import { Notice } from '../../components/Notice.tsx';
import { Section } from '../../components/Page.tsx';
import { Sentence, Text } from '../../components/Text.tsx';
import { exampleInWords } from './text.ts';

/** What the draft would change, as the server evaluated it. It compares decisions only. */
export function PolicyChanges({ preview, revision }: { preview: PolicyPreview; revision: string }) {
  const wider = preview.changes.filter((change) => change.widens).length;
  return (
    <Section title={`What changes from ${revision}`}>
      {preview.changes.length === 0 ? (
        <Notice title="No decision changes">
          <p>
            Every agent gets the same decision as before. A changed reason code may still change
            what Aegis tells an agent, and this check does not list that.
          </p>
        </Notice>
      ) : (
        <>
          <p>
            {wider === 0
              ? 'No agent gains access.'
              : wider === 1
                ? '1 change gives an agent more access. It is listed first.'
                : `${String(wider)} changes give agents more access. They are listed first.`}
          </p>
          <ChangeEntries changes={preview.changes} />
        </>
      )}
    </Section>
  );
}

export function ChangeEntries({ changes }: { changes: PolicyChange[] }) {
  // New grants lead, whatever order arrives.
  const ordered = [...changes].sort((a, b) => Number(b.widens) - Number(a.widens));
  return (
    <ul className="decision-changes">
      {ordered.map((change, index) => (
        <li
          key={`${String(index)}/${change.agent}/${change.integration}/${change.tool}`}
          data-widens={change.widens}
        >
          <div>
            <p>
              {change.example === null ? (
                <strong>Possibly more access: </strong>
              ) : change.widens ? (
                <strong>More access: </strong>
              ) : (
                'Less access: '
              )}
              <Text>{change.agent}</Text> using <Text>{change.tool}</Text> on{' '}
              <Text>{change.integration}</Text>
            </p>
            <Example change={change} />
          </div>
          <BeforeAfter before={change.before.decision} after={change.after.decision} />
        </li>
      ))}
    </ul>
  );
}

function Example({ change }: { change: PolicyChange }) {
  if (change.example === null) {
    return (
      <p className="cell-note">
        The rules for this tool have too many conditions to compare every request. The decisions
        show the most that a request may get.
      </p>
    );
  }
  const words = exampleInWords(change.example);
  return (
    <>
      {words === null ? null : (
        <p className="cell-note">
          <Sentence>{words}</Sentence>
        </p>
      )}
      {change.more ? (
        <p className="cell-note">
          <strong>More requests change like this.</strong> There are too many kinds of them to list.
        </p>
      ) : null}
    </>
  );
}

export function BeforeAfter({ before, after }: { before: string; after: string }) {
  return (
    <p className="before-after">
      <span className="visually-hidden">from </span>
      <Decision value={before} />
      <span className="to">to</span>
      <Decision value={after} />
    </p>
  );
}
