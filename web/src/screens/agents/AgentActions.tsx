import { useEffect, useRef, useState, type RefObject, type SubmitEvent } from 'react';
import { flushSync } from 'react-dom';
import { isUncertain, statusOf } from '../../api/errors.ts';
import type { Agent, IssuedCredential } from '../../api/types.ts';
import { useAnnounce } from '../../components/Announcer.tsx';
import { Button } from '../../components/Button.tsx';
import { ConfirmButton, Dialog } from '../../components/Dialog.tsx';
import { InputField, SelectField } from '../../components/Field.tsx';
import { focusFirstError, holdFocus } from '../../components/focus.ts';
import { ActionError, LoadError, Loading, Notice } from '../../components/Notice.tsx';
import { Text } from '../../components/Text.tsx';
import { visible } from '../../components/visible.ts';
import { useResource } from '../../resource.ts';
import { useApi } from '../../session.tsx';
import { daysError, daysHint, daysLabel, hoursError, parseDays, parseHours } from './validation.ts';

export interface ActionProps {
  agent: Agent;
  returnFocus: RefObject<HTMLElement | null>;
  onRecord: (agent: Agent) => void;
  /** Reads the agent again. Answers `undefined` if Aegis did not say what it has. */
  reread: () => Promise<Agent | undefined>;
  onClose: () => void;
}

interface Failure {
  error: unknown;
  /** Whether the agent was read again after it. */
  checked: boolean;
}

/**
 * Sends one conditional change. After a stale tag or a lost answer it reads the
 * agent again. That finds a change that was made, and otherwise the next attempt
 * starts from what the server has now.
 */
function useAgentChange({ agent, reread }: Pick<ActionProps, 'agent' | 'reread'>) {
  // The page behind the dialog keeps reading. What a person is asked must not
  // change meanwhile, and the old tag makes the server refuse if it did.
  const [asked, setAsked] = useState(agent);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<Failure | null>(null);
  /** After a lost answer the change can still arrive, and then the page shows it. */
  const awaited = useRef<((now: Agent) => boolean) | null>(null);

  useEffect(() => {
    if (awaited.current?.(agent)) awaited.current = null;
  }, [agent]);

  async function run(
    change: (asked: Agent) => Promise<void>,
    /** Looks for the change in the agent, if it can be seen there. */
    found: (now: Agent) => boolean = () => false,
  ) {
    const giveBack = holdFocus();
    setBusy(true);
    setFailure(null);
    awaited.current = null;
    try {
      await change(asked);
    } catch (error) {
      const now = isUncertain(error) || statusOf(error) === 412 ? await reread() : undefined;
      if (now && found(now)) return;
      if (isUncertain(error)) awaited.current = found;
      flushSync(() => {
        if (now) setAsked(now);
        setFailure({ error, checked: now !== undefined });
        setBusy(false);
      });
      giveBack();
    } finally {
      setBusy(false);
    }
  }

  return { asked, busy, failure, run };
}

function ChangeFailure({ failure, lost }: { failure: Failure | null; lost?: string }) {
  if (!failure) return null;
  const { error, checked } = failure;
  if (isUncertain(error)) {
    return (
      <Notice tone="warn" title="The answer was lost" role="alert">
        <p>
          {lost ??
            (checked
              ? 'Aegis does not show the change. It may still arrive. Look at the page again before you repeat it.'
              : 'The change may have been made, and that could not be checked. Look at the page once Aegis answers again.')}
        </p>
      </Notice>
    );
  }
  if (statusOf(error) === 412) {
    return (
      <Notice tone="warn" title="This agent changed" role="alert">
        <p>
          It changed after you opened this, so Aegis did nothing now.{' '}
          {checked
            ? 'The page shows the current values. Check them, then try again.'
            : 'The current values could not be read. Look at the page before you try again.'}
        </p>
      </Notice>
    );
  }
  return <ActionError error={error} />;
}

export function RotateCredential({
  agent,
  returnFocus,
  reread,
  onClose,
  onIssued,
}: ActionProps & { onIssued: (issued: IssuedCredential) => void }) {
  const api = useApi();
  const [hours, setHours] = useState('24');
  const [days, setDays] = useState('0');
  const [tried, setTried] = useState(false);
  const { asked, busy, failure, run } = useAgentChange({ agent, reread });
  const ttl = parseHours(hours);
  const renewable = parseDays(days);

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (ttl === null || renewable === null) {
      flushSync(() => {
        setTried(true);
      });
      focusFirstError(event.currentTarget);
      return;
    }
    void run(async ({ id, etag }) => {
      onIssued(await api.rotateAgent(id, etag, ttl, renewable));
    });
  }

  return (
    <Dialog
      title="Rotate the credential"
      onClose={onClose}
      returnFocus={returnFocus}
      dismissible={!busy}
    >
      <p>
        Every credential and MCP token that <Text>{asked.name}</Text> holds stops working at once.
        You get one new token to install.
      </p>
      <form className="stack" onSubmit={submit} noValidate>
        <InputField
          label="Credential lifetime in hours"
          hint="From 1 to 24."
          inputMode="numeric"
          maxLength={2}
          disabled={busy}
          value={hours}
          error={tried && ttl === null ? hoursError : null}
          onChange={(event) => {
            setHours(event.target.value);
          }}
        />
        <InputField
          label={daysLabel}
          hint={daysHint}
          inputMode="numeric"
          maxLength={2}
          disabled={busy}
          value={days}
          error={tried && renewable === null ? daysError : null}
          onChange={(event) => {
            setDays(event.target.value);
          }}
        />
        <ChangeFailure
          failure={failure}
          lost="The old credential may already be dead, and the new token can never be shown. Rotate again to get one."
        />
        <div className="dialog-actions">
          <Button onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <ConfirmButton type="submit" tone="strong" busy={busy}>
            {busy ? 'Rotating' : 'Rotate credential'}
          </ConfirmButton>
        </div>
      </form>
    </Dialog>
  );
}

export function ChangeStatus({ agent, returnFocus, onRecord, reread, onClose }: ActionProps) {
  const api = useApi();
  const { asked, busy, failure, run } = useAgentChange({ agent, reread });
  const disabling = asked.status === 'active';
  const wanted = disabling ? 'disabled' : 'active';

  return (
    <Dialog
      title={disabling ? 'Disable this agent?' : 'Enable this agent?'}
      onClose={onClose}
      returnFocus={returnFocus}
      dismissible={!busy}
    >
      <p>
        {disabling ? (
          <>
            Aegis will deny every new request from <Text>{asked.name}</Text>. A call that is already
            on its way to the target may still finish.
          </>
        ) : (
          <>
            <Text>{asked.name}</Text> may ask again. The active policy decides what it gets.
            {asked.credentials.some((credential) => credential.renewable_until !== null)
              ? ' It can no longer renew its token. Rotate the credential to allow that again.'
              : null}
          </>
        )}
      </p>
      <ChangeFailure failure={failure} />
      <div className="dialog-actions">
        <Button onClick={onClose} disabled={busy}>
          Cancel
        </Button>
        <ConfirmButton
          tone={disabling ? 'danger' : 'primary'}
          busy={busy}
          onClick={() =>
            void run(
              async ({ id, etag }) => {
                onRecord(await api.updateAgent(id, etag, { status: wanted }));
                onClose();
              },
              (now) => {
                if (now.status !== wanted) return false;
                onClose();
                return true;
              },
            )
          }
        >
          {disabling ? 'Disable agent' : 'Enable agent'}
        </ConfirmButton>
      </div>
    </Dialog>
  );
}

export function ChangeOwner({ agent, returnFocus, onRecord, reread, onClose }: ActionProps) {
  const api = useApi();
  const announce = useAnnounce();
  const people = useResource('people', (read) => api.people(read));
  const [owner, setOwner] = useState(agent.owner_id);
  const { asked, busy, failure, run } = useAgentChange({ agent, reread });

  function done() {
    announce('Owner changed.');
    onClose();
  }

  function submit(event: SubmitEvent) {
    event.preventDefault();
    void run(
      async ({ id, etag }) => {
        onRecord(await api.updateAgent(id, etag, { owner_id: owner }));
        done();
      },
      (now) => {
        if (now.owner_id !== owner) return false;
        done();
        return true;
      },
    );
  }

  return (
    <Dialog
      title="Change the owner"
      onClose={onClose}
      returnFocus={returnFocus}
      dismissible={!busy}
    >
      <p>The owner answers for this agent and cannot review its requests.</p>
      <form className="stack" onSubmit={submit} noValidate>
        {people.data ? (
          <SelectField
            label="Owner"
            disabled={busy}
            value={owner}
            onChange={(event) => {
              setOwner(event.target.value);
            }}
          >
            {people.data
              .filter((person) => person.status === 'active' || person.id === asked.owner_id)
              .map((person) => (
                <option key={person.id} value={person.id}>
                  {visible(person.display_name)}
                </option>
              ))}
          </SelectField>
        ) : people.error ? (
          <LoadError error={people.error} onRetry={() => void people.refresh()} />
        ) : (
          <Loading what="possible owners" />
        )}
        <ChangeFailure failure={failure} />
        <div className="dialog-actions">
          <Button onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <ConfirmButton
            type="submit"
            tone="primary"
            busy={busy}
            disabled={!people.data || owner === asked.owner_id}
          >
            {busy ? 'Changing owner' : 'Change owner'}
          </ConfirmButton>
        </div>
      </form>
    </Dialog>
  );
}
