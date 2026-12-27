import { useState, type RefObject, type SubmitEvent } from 'react';
import { flushSync } from 'react-dom';
import { isUncertain, reasonOf } from '../../api/errors.ts';
import type { IssuedCredential } from '../../api/types.ts';
import { Button } from '../../components/Button.tsx';
import { ConfirmButton, Dialog } from '../../components/Dialog.tsx';
import { InputField, SelectField } from '../../components/Field.tsx';
import { focusFirstError } from '../../components/focus.ts';
import { ActionError, LoadError, Loading, Notice } from '../../components/Notice.tsx';
import { visible } from '../../components/visible.ts';
import { useResource } from '../../resource.ts';
import { useApi } from '../../session.tsx';
import { TokenDialog } from './TokenDialog.tsx';
import {
  daysError,
  daysHint,
  daysLabel,
  hoursError,
  NAME,
  parseDays,
  parseHours,
} from './validation.ts';

interface RegisterAgentProps {
  returnFocus: RefObject<HTMLElement | null>;
  onChanged: () => void;
  onClose: () => void;
}

export function RegisterAgent({ returnFocus, onChanged, onClose }: RegisterAgentProps) {
  const api = useApi();
  const people = useResource('people', (read) => api.people(read));
  const [name, setName] = useState('');
  const [owner, setOwner] = useState('');
  const [hours, setHours] = useState('24');
  const [days, setDays] = useState('0');
  const [tried, setTried] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [issued, setIssued] = useState<IssuedCredential | null>(null);

  const ttl = parseHours(hours);
  const renewable = parseDays(days);
  const nameTaken = reasonOf(failure) === 'name_taken';

  async function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    if (!NAME.test(name) || owner === '' || ttl === null || renewable === null) {
      flushSync(() => {
        setTried(true);
      });
      focusFirstError(form);
      return;
    }
    setBusy(true);
    setFailure(null);
    try {
      setIssued(await api.createAgent(name, owner, ttl, renewable));
      onChanged();
    } catch (error) {
      if (isUncertain(error)) onChanged();
      flushSync(() => {
        setFailure(error);
        setBusy(false);
      });
      focusFirstError(form);
    }
  }

  if (issued) return <TokenDialog issued={issued} returnFocus={returnFocus} onClose={onClose} />;

  return (
    <Dialog
      title="Register an agent"
      onClose={onClose}
      returnFocus={returnFocus}
      dismissible={!busy}
    >
      <p>
        A new agent gets one credential and no permissions. It can do nothing until a policy names
        it.
      </p>
      {people.data ? (
        <form className="stack" onSubmit={(event) => void submit(event)} noValidate>
          <InputField
            label="Name"
            hint="Lowercase letters, digits and hyphens, such as triage-bot. It cannot change later."
            maxLength={63}
            disabled={busy}
            value={name}
            error={
              tried && !NAME.test(name)
                ? 'Start with a letter. Use 2 to 63 lowercase letters, digits or hyphens.'
                : nameTaken
                  ? 'That name is in use. Choose another.'
                  : null
            }
            onChange={(event) => {
              setName(event.target.value);
              if (nameTaken) setFailure(null);
            }}
          />
          <SelectField
            label="Owner"
            hint="The person who answers for this agent. The owner cannot review its requests."
            disabled={busy}
            value={owner}
            error={tried && owner === '' ? 'Choose an owner.' : null}
            onChange={(event) => {
              setOwner(event.target.value);
            }}
          >
            <option value="">Choose a person</option>
            {people.data
              .filter((person) => person.status === 'active')
              .map((person) => (
                <option key={person.id} value={person.id}>
                  {visible(person.display_name)}
                </option>
              ))}
          </SelectField>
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
          {failure && !nameTaken ? (
            isUncertain(failure) ? (
              <Notice tone="warn" title="The answer was lost" role="alert">
                <p>
                  The agent may exist now. Close this and look for it in the list. If it is there,
                  rotate its credential, because this token can never be shown.
                </p>
              </Notice>
            ) : (
              <ActionError error={failure} />
            )
          ) : null}
          <div className="dialog-actions">
            <Button onClick={onClose} disabled={busy}>
              Cancel
            </Button>
            <ConfirmButton type="submit" tone="primary" busy={busy}>
              {busy ? 'Registering' : 'Register agent'}
            </ConfirmButton>
          </div>
        </form>
      ) : (
        <>
          {people.error ? (
            <LoadError error={people.error} onRetry={() => void people.refresh()} />
          ) : (
            <Loading what="possible owners" />
          )}
          <div className="dialog-actions">
            <Button onClick={onClose}>Cancel</Button>
          </div>
        </>
      )}
    </Dialog>
  );
}
