import { useEffect, useId, useRef, useState, type RefObject, type SubmitEvent } from 'react';
import { flushSync } from 'react-dom';
import { isUncertain, statusOf } from '../../api/errors.ts';
import type { CallDetail, ReconcileEffect } from '../../api/types.ts';
import { useCheck } from '../../check.ts';
import { Button } from '../../components/Button.tsx';
import { useAnnounce } from '../../components/Announcer.tsx';
import { CopyButton } from '../../components/CopyButton.tsx';
import { ConfirmButton, Dialog } from '../../components/Dialog.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { InputField } from '../../components/Field.tsx';
import { focusFirstError, useLeavingFocus } from '../../components/focus.ts';
import { ActionError, Notice } from '../../components/Notice.tsx';
import { OutcomeGlyph } from '../../components/Outcome.tsx';
import { Section } from '../../components/Page.tsx';
import { useServerNow } from '../../connection.ts';
import { Code, Text } from '../../components/Text.tsx';
import type { OutcomeForm } from '../../labels.ts';
import { useOwnChanges } from '../../ownChanges.ts';
import { useApi, useMe } from '../../session.tsx';
import { ticketLink } from '../../ticket.ts';
import { age, toMillis } from '../../time.ts';

const RECEIPT = /^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$/;

interface Choice {
  effect: ReconcileEffect;
  form: OutcomeForm;
  label: string;
  /** What a person must have seen to choose it. */
  proof: string;
  record: string;
}

const choices: Choice[] = [
  {
    effect: 'effect_confirmed',
    form: 'done',
    label: 'It happened',
    proof: 'The receipt says that the change was made.',
    record: 'Record that it happened',
  },
  {
    effect: 'no_effect',
    form: 'undone',
    label: 'Nothing happened',
    proof: 'The target confirms that it changed nothing for this ID.',
    record: 'Record that nothing happened',
  },
];

/** What a person found. Without a receipt there is nothing to record. */
type Finding = ReconcileEffect | 'no receipt';

/** What this person sent, while Aegis did not confirm it. */
export interface OwnAttempt {
  effect: ReconcileEffect;
  receipt: string;
  lost: boolean;
}

export interface ReconcileFormProps {
  call: CallDetail;
  onChanged: (call: CallDetail) => void;
  /** Reads the call again. Answers `undefined` if Aegis did not say what it has. */
  reread: () => Promise<CallDetail | undefined>;
  /** Aegis refused the record, or its answer was lost. A later refresh may tell more. */
  onAttempt: (attempt: OwnAttempt | null) => void;
}

/** Records what a receipt shows. Nothing here can send the request again. */
export function ReconcileForm({ call, onChanged, reread, onAttempt }: ReconcileFormProps) {
  const api = useApi();
  const own = useOwnChanges();
  const integrations = useCheck(
    'integrations',
    'integrations',
    (read) => api.integrations(read),
    null,
  );
  const [finding, setFinding] = useState<Finding | null>(null);
  const [receipt, setReceipt] = useState('');
  const [tried, setTried] = useState(false);
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [lost, setLost] = useState<'still unknown' | 'not checked' | null>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const missingId = useId();

  const receiptOk = RECEIPT.test(receipt);
  const choice = choices.find((each) => each.effect === finding);
  const effect = choice?.effect ?? null;
  const nothingFound = finding === 'no receipt';
  const target = integrations.data?.find((each) => each.id === call.integration_id)?.target_label;

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (nothingFound) return;
    if (effect === null || !receiptOk) {
      flushSync(() => {
        setTried(true);
      });
      focusFirstError(event.currentTarget);
      return;
    }
    setFailure(null);
    setLost(null);
    setAsking(true);
  }

  async function record() {
    if (effect === null) return;
    setBusy(true);
    onAttempt(null);
    own.add(call.call_id);
    try {
      onChanged(await api.reconcile(call.call_id, effect, receipt));
    } catch (error) {
      if (isUncertain(error) || statusOf(error) === 409) {
        onAttempt({ effect, receipt, lost: isUncertain(error) });
        // The record may have been written. Look before offering the form again.
        const now = await reread();
        if (isUncertain(error)) setLost(now === undefined ? 'not checked' : 'still unknown');
      }
      setFailure(error);
    } finally {
      setBusy(false);
      setAsking(false);
    }
  }

  return (
    <Section title="Record the outcome" actions={<Unanswered call={call} />}>
      <p className="reconcile-why">
        Sending this again could repeat the change. Aegis blocks new changes to{' '}
        <Text>{call.resource}</Text> until you record what happened.
      </p>
      <ol className="reconcile-steps">
        <li>
          <p>Copy this call ID.</p>
          <p className="reconcile-key with-copy">
            <Code>{call.call_id}</Code>
            <CopyButton value={call.call_id} label="Copy the call ID" compact />
          </p>
        </li>
        <li>
          <p>
            Look it up at {target === undefined ? 'the target' : <Text>{target}</Text>}. Its receipt
            has this ID as its key.
          </p>
          <TicketOf call={call} />
        </li>
      </ol>
      <form className="reconcile" onSubmit={submit} noValidate>
        <fieldset
          data-invalid={tried && finding === null ? true : undefined}
          aria-describedby={tried && finding === null ? missingId : undefined}
        >
          <legend>What did you find?</legend>
          <div className="choices">
            {[
              ...choices.map(({ effect: found, label, proof }) => ({ found, label, proof })),
              {
                found: 'no receipt' as const,
                label: 'I found no receipt',
                proof: 'The change may still have been made.',
              },
            ].map(({ found, label, proof }) => (
              <label key={found} className="choice">
                <input
                  type="radio"
                  name="effect"
                  checked={finding === found}
                  onChange={() => {
                    setFinding(found);
                  }}
                />
                <span>
                  {label} <span className="choice-note">{proof}</span>
                </span>
              </label>
            ))}
          </div>
          {tried && finding === null ? (
            <p className="field-error" id={missingId}>
              Choose what you found.
            </p>
          ) : null}
        </fieldset>
        {nothingFound ? (
          <LeaveOpen target={target} />
        ) : (
          <>
            <InputField
              label="Receipt reference"
              hint="The receipt’s own ID at the target, never its content."
              maxLength={128}
              value={receipt}
              error={
                tried && !receiptOk
                  ? 'Use 3 to 128 letters, digits, dots, colons, hyphens or underscores.'
                  : null
              }
              onChange={(event) => {
                setReceipt(event.target.value);
              }}
            />
            <Button
              type="submit"
              tone={effect !== null && receiptOk ? 'primary' : 'waiting'}
              ref={opener}
            >
              Continue
            </Button>
            <p className="reconcile-next">
              {effect === null
                ? 'Choose what you found first. '
                : receiptOk
                  ? 'You check it on the next step. '
                  : 'The reference of the receipt is still missing. '}
              Recording it sends nothing to the target.
            </p>
          </>
        )}
      </form>
      {lost ? (
        <Notice tone="warn" title="The answer was lost" role="alert">
          <p>
            {lost === 'still unknown'
              ? 'The server still shows this call as unknown. Your record may arrive late.'
              : 'Your record may have arrived, and that could not be checked.'}{' '}
            Reload before you try again.
          </p>
        </Notice>
      ) : failure ? (
        <ActionError error={failure} />
      ) : null}
      {asking && choice ? (
        <ConfirmDialog
          call={call}
          choice={choice}
          receipt={receipt}
          busy={busy}
          returnFocus={opener}
          onCancel={() => {
            setAsking(false);
          }}
          onConfirm={() => void record()}
        />
      ) : null}
    </Section>
  );
}

/** Takes the place of the field and the button, while the focus stays on the choice. */
function LeaveOpen({ target }: { target: string | undefined }) {
  const announce = useAnnounce();
  useEffect(() => {
    announce('Leave this call open. There is nothing to record.');
  }, [announce]);
  return (
    <p className="reconcile-open">
      <strong>Leave this call open.</strong> Ask the person who runs{' '}
      {target === undefined ? 'the target' : <Text>{target}</Text>}. The change may have been made
      without a receipt that you can find.
    </p>
  );
}

/** If a person reviewed the change, its ticket is the nearest way to the target. */
function TicketOf({ call }: { call: CallDetail }) {
  const api = useApi();
  const id = call.approval_id;
  const { data, error, refresh } = useCheck(
    'approval',
    `ticket:${id ?? ''}`,
    (read) => (id === null ? Promise.resolve(null) : api.approval(id, read)),
    null,
  );
  const ticket = ticketLink(data?.ticket_url ?? null);
  if (error && ticket === null) return <TicketUnread onRetry={() => void refresh()} />;
  return ticket === null ? null : (
    <p>
      <a href={ticket} target="_blank" rel="noopener noreferrer">
        Open the ticket at its source (new tab)
      </a>
    </p>
  );
}

function TicketUnread({ onRetry }: { onRetry: () => void }) {
  const region = useLeavingFocus<HTMLParagraphElement>();
  return (
    <p className="reconcile-ticket" ref={region}>
      The link to its ticket could not be read.
      <Button onClick={onRetry}>Try again</Button>
    </p>
  );
}

/** How long nobody knows. */
export function Unanswered({ call }: { call: CallDetail }) {
  const now = useServerNow();
  const sent = call.events.find(({ kind }) => kind === 'call.permitted')?.at ?? call.created_at;
  return <p className="unanswered">{age(now - toMillis(sent))} without an answer</p>;
}

/** What became of a record that Aegis refused, or whose answer was lost. */
export function OwnRecord({
  attempt,
  stored,
}: {
  attempt: OwnAttempt;
  stored: NonNullable<CallDetail['reconciliation']>;
}) {
  const me = useMe();
  const mine = stored.by === me.display_name;
  if (mine && stored.effect === attempt.effect && stored.receipt_ref === attempt.receipt) {
    return (
      <Notice
        title={
          attempt.lost
            ? 'The answer was lost, but your record is stored'
            : 'This record was stored already'
        }
        role="alert"
      >
        <p>Nothing is left to do for this call.</p>
      </Notice>
    );
  }
  const choice = choices.find((each) => each.effect === attempt.effect);
  if (mine) {
    return (
      <Notice tone="warn" title="Your earlier record is stored" role="alert">
        <p>
          It names the receipt <Code>{stored.receipt_ref}</Code>. The later record was not stored:{' '}
          {choice?.label}, receipt <Code>{attempt.receipt}</Code>. Nobody can change a recorded
          outcome in this console.
        </p>
      </Notice>
    );
  }
  return (
    <Notice tone="warn" title="Someone recorded the outcome first" role="alert">
      <p>
        This is the record of <Text>{stored.by}</Text>. Your record was not stored: {choice?.label},
        receipt <Code>{attempt.receipt}</Code>.
      </p>
      <p>
        {stored.effect === attempt.effect
          ? 'Both records say the same.'
          : 'The two records do not agree. Compare the receipts with that person.'}{' '}
        Nobody can change a recorded outcome in this console.
      </p>
    </Notice>
  );
}

function ConfirmDialog({
  call,
  choice,
  receipt,
  busy,
  returnFocus,
  onCancel,
  onConfirm,
}: {
  call: CallDetail;
  choice: Choice;
  receipt: string;
  busy: boolean;
  returnFocus: RefObject<HTMLElement | null>;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  return (
    <Dialog
      title={`${choice.record}?`}
      onClose={onCancel}
      returnFocus={returnFocus}
      dismissible={!busy}
    >
      <Facts>
        <Fact label="Call">
          <Code>{call.call_id}</Code>
        </Fact>
        <Fact label="Resource">
          <Text>{call.resource}</Text>
        </Fact>
        <Fact label="Receipt shows">
          <span className="outcome" data-form={choice.form}>
            <OutcomeGlyph form={choice.form} />
            {choice.label}
          </span>
        </Fact>
        <Fact label="Receipt">
          <Code>{receipt}</Code>
        </Fact>
      </Facts>
      <p>
        You cannot change this later. Aegis then allows new changes to <Text>{call.resource}</Text>{' '}
        again.
      </p>
      <div className="dialog-actions">
        <Button onClick={onCancel} disabled={busy}>
          Cancel
        </Button>
        <ConfirmButton tone="primary" onClick={onConfirm} busy={busy}>
          {busy ? 'Recording' : choice.record}
        </ConfirmButton>
      </div>
    </Dialog>
  );
}
