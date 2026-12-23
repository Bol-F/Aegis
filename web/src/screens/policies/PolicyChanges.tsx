import type { PolicyChange, PolicyPreview } from '../../api/types.ts';
import { Decision } from '../../components/Decision.tsx';
import { Notice } from '../../components/Notice.tsx';
import { Section } from '../../components/Page.tsx';
import { Text } from '../../components/Text.tsx';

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
      {ordered.map((change) => (
        <li
          key={`${change.agent}/${change.integration}/${change.tool}`}
          data-widens={change.widens}
        >
          <p>
            {change.widens ? <strong>More access: </strong> : 'Less access: '}
            <Text>{change.agent}</Text> using <Text>{change.tool}</Text> on{' '}
            <Text>{change.integration}</Text>
          </p>
          <p className="before-after">
            <span className="visually-hidden">from </span>
            <Decision value={change.before.decision} />
            <span className="to">to</span>
            <Decision value={change.after.decision} />
          </p>
        </li>
      ))}
    </ul>
  );
}
