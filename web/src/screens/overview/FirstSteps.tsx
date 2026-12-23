import type { ReactNode } from 'react';
import { Section } from '../../components/Page.tsx';
import { Code } from '../../components/Text.tsx';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useMe } from '../../session.tsx';
import type { Setup } from './attention.ts';

/** The way from an empty installation to the first call that Aegis governs. */
export function FirstSteps({ setup }: { setup: Setup }) {
  const operator = useMe().roles.includes('operator');
  return (
    <Section title="Steps to the first governed call">
      <ol className="first-steps">
        <Step title="Connect a target" done={setup.connected}>
          The person who runs the server adds it with <Code>aegis admin apply</Code>. See{' '}
          <Link to={paths.integrations()}>what is connected</Link>.
        </Step>
        <Step title="Register an agent" done={setup.registered}>
          {operator ? 'You do this in ' : 'An operator does this in '}
          <Link to={paths.agents()}>Agents</Link>. Aegis shows its token once, with an example
          request.
        </Step>
        <Step title="Publish a rule for it" done={setup.permitted}>
          Without a rule Aegis denies every call. A rule in{' '}
          <Link to={paths.policies()}>Policies</Link> can allow a read, or hold a change until a
          reviewer decides.
        </Step>
        <Step title="Let the agent ask" done={false}>
          The agent sends its request to Aegis and not to the target. Its call then appears in{' '}
          <Link to={paths.events()}>Events</Link>, with the decision and what happened. A request
          that Aegis cannot read appears there too, with what is wrong with it.
        </Step>
      </ol>
    </Section>
  );
}

function Step({
  title,
  done,
  children,
}: {
  title: string;
  done: boolean | null;
  children: ReactNode;
}) {
  return (
    <li data-done={done === true}>
      <h3>
        {title}
        {done ? <span className="badge">Done</span> : null}
        {done === null ? <span className="badge">Not known while dispatch is closed</span> : null}
      </h3>
      <p>{children}</p>
    </li>
  );
}
