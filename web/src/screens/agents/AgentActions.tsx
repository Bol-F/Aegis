import { useState, type ReactNode, type RefObject, type SubmitEvent } from 'react';
import { isUncertain, statusOf } from '../../api/errors.ts';
import type { Agent, IssuedCredential } from '../../api/types.ts';
import { useAnnounce } from '../../components/Announcer.tsx';
import { Button } from '../../components/Button.tsx';
import { Dialog } from '../../components/Dialog.tsx';
import { InputField, SelectField } from '../../components/Field.tsx';
import { ActionError, LoadError, Loading, Notice } from '../../components/Notice.tsx';
import { Text } from '../../components/Text.tsx';
import { visible } from '../../components/visible.ts';
import { useResource } from '../../resource.ts';
import { useApi } from '../../session.tsx';
import { hoursError, parseHours } from './validation.ts';

interface ActionProps {
  agent: Agent;
  returnFocus: RefObject<HTMLElement | null>;
  onRecord: (agent: Agent) => void;
  onRefresh: () => Promise<void>;
  onClose: () => void;
}

/**
 * Sends one conditional change. After a stale tag or a lost answer it reads the
 * agent again, so the next attempt starts from what the server has now.
 */
function useAgentChange(onRefresh: () => Promise<void>) {
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);

  async function run(change: () => Promise<void>) {
    setBusy(true);
    setFailure(null);
    try {
      await change();
    } catch (error) {
      if (isUncertain(error) || statusOf(error) === 412) await onRefresh();
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  return { busy, failure, run };
}

function ChangeFailure({ failure, lost }: { failure: unknown; lost: ReactNode }) {
  if (!failure) return null;
  if (isUncertain(failure)) {
    return (
      <Notice tone="warn" title="The answer was lost" role="alert">
        <p>{lost}</p>
      </Notice>
    );
  }
  if (statusOf(failure) === 412) {
    return (
      <Notice tone="warn" title="This agent changed" role="alert">
        <p>
          Someone changed it after you opened it. Nothing was done. The page now shows the current
          values. Check them, then try again.
        </p>
      </Notice>
    );
  }
  return <ActionError error={failure} />;
}

export function RotateCredential({
  agent,
  returnFocus,
  onRefresh,
  onClose,
  onIssued,
}: ActionProps & { onIssued: (issued: IssuedCredential) => void }) {
  const api = useApi();
  const [hours, setHours] = useState('24');
  const [tried, setTried] = useState(false);
  const { busy, failure, run } = useAgentChange(onRefresh);
  const ttl = parseHours(hours);

  function submit(event: SubmitEvent) {
    event.preventDefault();
    setTried(true);
    if (ttl === null) return;
    void run(async () => {
      onIssued(await api.rotateAgent(agent.id, agent.etag, ttl));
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
        Every credential and MCP token that <Text>{agent.name}</Text> holds stops working at once.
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
        <ChangeFailure
          failure={failure}
          lost="The old credential may already be dead, and the new token can never be shown. Rotate again to get one."
        />
        <div className="dialog-actions">
          <Button onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button type="submit" tone="strong" busy={busy}>
            {busy ? 'Rotating' : 'Rotate credential'}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

export function ChangeStatus({ agent, returnFocus, onRecord, onRefresh, onClose }: ActionProps) {
  const api = useApi();
  const announce = useAnnounce();
  const { busy, failure, run } = useAgentChange(onRefresh);
  const disabling = agent.status === 'active';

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
            Aegis will deny every new request from <Text>{agent.name}</Text>. A call that is already
            on its way to the target may still finish.
          </>
        ) : (
          <>
            <Text>{agent.name}</Text> may ask again. The active policy decides what it gets.
          </>
        )}
      </p>
      <ChangeFailure
        failure={failure}
        lost="The change may have been made. The page now shows what Aegis has. Check the status before you try again."
      />
      <div className="dialog-actions">
        <Button onClick={onClose} disabled={busy}>
          Cancel
        </Button>
        <Button
          tone={disabling ? 'strong' : 'primary'}
          busy={busy}
          onClick={() =>
            void run(async () => {
              onRecord(
                await api.updateAgent(agent.id, agent.etag, {
                  status: disabling ? 'disabled' : 'active',
                }),
              );
              announce(disabling ? 'Agent disabled.' : 'Agent enabled.');
              onClose();
            })
          }
        >
          {disabling ? 'Disable agent' : 'Enable agent'}
        </Button>
      </div>
    </Dialog>
  );
}

export function ChangeOwner({ agent, returnFocus, onRecord, onRefresh, onClose }: ActionProps) {
  const api = useApi();
  const announce = useAnnounce();
  const people = useResource('people', (read) => api.people(read));
  const [owner, setOwner] = useState(agent.owner_id);
  const { busy, failure, run } = useAgentChange(onRefresh);

  function submit(event: SubmitEvent) {
    event.preventDefault();
    void run(async () => {
      onRecord(await api.updateAgent(agent.id, agent.etag, { owner_id: owner }));
      announce('Owner changed.');
      onClose();
    });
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
              .filter((person) => person.status === 'active' || person.id === agent.owner_id)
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
        <ChangeFailure
          failure={failure}
          lost="The change may have been made. The page now shows what Aegis has."
        />
        <div className="dialog-actions">
          <Button onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button
            type="submit"
            tone="primary"
            busy={busy}
            disabled={!people.data || owner === agent.owner_id}
          >
            {busy ? 'Changing owner' : 'Change owner'}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
