import { useId, useRef, useState, type RefObject, type SubmitEvent } from 'react';
import { flushSync } from 'react-dom';
import { isUncertain, statusOf } from '../../api/errors.ts';
import type { CallDetail, ReconcileEffect } from '../../api/types.ts';
import { useCheck } from '../../check.ts';
import { Button } from '../../components/Button.tsx';
import { CopyButton } from '../../components/CopyButton.tsx';
import { Dialog } from '../../components/Dialog.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { InputField } from '../../components/Field.tsx';
import { focusFirstError } from '../../components/focus.ts';
import { ActionError, Notice } from '../../components/Notice.tsx';
import { OutcomeGlyph } from '../../components/Outcome.tsx';
import { Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import type { OutcomeForm } from '../../labels.ts';
import { useOwnChanges } from '../../ownChanges.ts';
import { useApi, useMe } from '../../session.tsx';

const RECEIPT = /^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$/;

const choices: { effect: ReconcileEffect; form: OutcomeForm; label: string; record: string }[] = [
  {
    effect: 'effect_confirmed',
    form: 'done',
    label: 'It happened',
    record: 'Record that it happened',
  },
  {
    effect: 'no_effect',
    form: 'undone',
    label: 'Nothing happened',
    record: 'Record that nothing happened',
  },
];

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
  const [effect, setEffect] = useState<ReconcileEffect | null>(null);
  const [receipt, setReceipt] = useState('');
  const [tried, setTried] = useState(false);
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [lost, setLost] = useState<'still unknown' | 'not checked' | null>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const missingId = useId();

  const receiptOk = RECEIPT.test(receipt);
  const choice = choices.find((each) => each.effect === effect);
  const target = integrations.data?.find((each) => each.id === call.integration_id)?.target_label;

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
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
    <Section title="Record the outcome">
      <div className="reconcile-how">
        <p>
          Sending this again could repeat the change. Aegis blocks new changes to{' '}
          <Text>{call.resource}</Text> until you record what happened.
        </p>
        <p>
          Find the receipt {target === undefined ? 'at the target' : 'at '}
          {target === undefined ? null : <Text>{target}</Text>}. Its key there is this call ID:
        </p>
        <p className="reconcile-key with-copy">
          <Code>{call.call_id}</Code>
          <CopyButton value={call.call_id} label="Copy the key" compact />
        </p>
      </div>
      <form className="reconcile" onSubmit={submit} noValidate>
        <fieldset
          data-invalid={tried && effect === null ? true : undefined}
          aria-describedby={tried && effect === null ? missingId : undefined}
        >
          <legend>What does the receipt show?</legend>
          <div className="choices">
            {choices.map((each) => (
              <label key={each.effect} className="choice">
                <input
                  type="radio"
                  name="effect"
                  checked={effect === each.effect}
                  onChange={() => {
                    setEffect(each.effect);
                  }}
                />
                {each.label}
              </label>
            ))}
          </div>
          {tried && effect === null ? (
            <p className="field-error" id={missingId}>
              Choose what the receipt shows.
            </p>
          ) : null}
        </fieldset>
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
          tone={effect !== null && receiptOk ? 'primary' : 'plain'}
          ref={opener}
        >
          Record the outcome
        </Button>
      </form>
      <div className="reconcile-else muted">
        <p>You check it once more before Aegis stores it. After that, nobody can change it.</p>
        <p>
          No receipt? Ask the person who runs the target, and leave this open. Recording the outcome
          sends nothing to the target.
        </p>
      </div>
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
  choice: (typeof choices)[number];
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
        <Button tone="primary" onClick={onConfirm} busy={busy}>
          {busy ? 'Recording' : choice.record}
        </Button>
      </div>
    </Dialog>
  );
}
