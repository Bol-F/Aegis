import type { ReactNode } from 'react';
import { Icon } from '../../components/Icon.tsx';
import { Section } from '../../components/Page.tsx';
import { Code } from '../../components/Text.tsx';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useMe } from '../../session.tsx';
import type { Setup } from './attention.ts';

/** The way from an empty installation to the first call that Aegis governs. */
export function FirstSteps({ setup }: { setup: Setup }) {
  const operator = useMe().roles.includes('operator');
  // The first step that is still open is the one to take now.
  const missing = [
    ...(setup.connected === false ? ['step 1'] : []),
    ...(setup.registered ? [] : ['step 2']),
  ];
  const next = [setup.connected, setup.registered, setup.permitted, false].indexOf(false);
  return (
    <Section title="Steps to the first governed call">
      <ol className="first-steps">
        <Step
          number={1}
          title="Connect a target"
          done={setup.connected}
          now={next === 0}
          who="for the person who runs the server"
        >
          They add it with <Code>aegis admin apply</Code> on that computer. See{' '}
          <Link to={paths.integrations()}>what is connected</Link>.
        </Step>
        <Step
          number={2}
          title="Register an agent"
          done={setup.registered}
          now={next === 1}
          can={operator}
          action={
            operator && !setup.registered ? (
              <Link className="button" data-tone="primary" to={paths.agents()}>
                Go to Agents
              </Link>
            ) : null
          }
        >
          {operator && !setup.registered ? null : (
            <>
              {operator ? 'You do this in ' : 'An operator does this in '}
              <Link to={paths.agents()}>Agents</Link>.{' '}
            </>
          )}
          Aegis shows its token once, with an example request.
        </Step>
        <Step
          number={3}
          title="Publish a rule for it"
          done={setup.permitted}
          now={next === 2}
          after={missing.length === 0 ? null : missing.join(' and ')}
        >
          Without a rule Aegis denies every call. A rule in{' '}
          <Link to={paths.policies()}>Policies</Link> can allow a read, or hold a change until a
          reviewer decides.
        </Step>
        <Step number={4} title="Let the agent ask" done={false} now={next === 3}>
          The agent sends its request to Aegis and not to the target. Its call then appears in{' '}
          <Link to={paths.events()}>Events</Link>, with the decision and what happened. A request
          that Aegis cannot read appears there too, with what is wrong with it.
        </Step>
      </ol>
    </Section>
  );
}

function Step({
  number,
  title,
  done,
  now,
  who,
  can = false,
  after = null,
  action,
  children,
}: {
  number: number;
  title: string;
  /** `null` if nobody can say. */
  done: boolean | null;
  now: boolean;
  /** Set if it is a step for someone else. */
  who?: string;
  /** This person can take the step, also before the ones above it are done. */
  can?: boolean;
  /** The step that has to be done before this one. */
  after?: string | null;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <li data-done={done === true} data-now={now} data-can={can && done === false}>
      <span className="step-mark" aria-hidden="true">
        {done === true ? <Icon name="copied" /> : number}
      </span>
      <h3>{title}</h3>
      {done === true ? <p className="step-state">Done</p> : null}
      {done === null ? <p className="step-state">Not known while dispatch is closed</p> : null}
      {now ? <p className="step-state">Next{who === undefined ? '' : `, ${who}`}</p> : null}
      {can && done === false && !now ? <p className="step-state">You can do this now</p> : null}
      {after !== null && done === false ? <p className="step-state">After {after}</p> : null}
      <p>{children}</p>
      {action}
    </li>
  );
}
