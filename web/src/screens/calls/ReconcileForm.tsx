import { useRef, useState, type RefObject, type SubmitEvent } from 'react';
import { isUncertain, statusOf } from '../../api/errors.ts';
import type { CallDetail, ReconcileEffect } from '../../api/types.ts';
import { useCheck } from '../../check.ts';
import { Button } from '../../components/Button.tsx';
import { Dialog } from '../../components/Dialog.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { InputField } from '../../components/Field.tsx';
import { ActionError, Notice } from '../../components/Notice.tsx';
import { OutcomeGlyph } from '../../components/Outcome.tsx';
import { Section } from '../../components/Page.tsx';
import { Code, ShortId, Text } from '../../components/Text.tsx';
import type { OutcomeForm } from '../../labels.ts';
import { useOwnChanges } from '../../ownChanges.ts';
import { useApi } from '../../session.tsx';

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

interface ReconcileFormProps {
  call: CallDetail;
  onChanged: (call: CallDetail) => void;
}

/** Records what a receipt shows. Nothing here can send the request again. */
export function ReconcileForm({ call, onChanged }: ReconcileFormProps) {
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

  const receiptOk = RECEIPT.test(receipt);
  const choice = choices.find((each) => each.effect === effect);
  const target = integrations.data?.find((each) => each.id === call.integration_id)?.target_label;

  function submit(event: SubmitEvent) {
    event.preventDefault();
    setTried(true);
    if (effect === null || !receiptOk) return;
    setFailure(null);
    setLost(null);
    setAsking(true);
  }

  async function record() {
    if (effect === null) return;
    setBusy(true);
    own.add(call.call_id);
    try {
      onChanged(await api.reconcile(call.call_id, effect, receipt));
    } catch (error) {
      if (isUncertain(error) || statusOf(error) === 409) {
        // The record may have been written. Look before offering the form again.
        let checked = false;
        try {
          onChanged(await api.call(call.call_id));
          checked = true;
        } catch {
          // Keep the form values. The next check decides.
        }
        if (isUncertain(error)) setLost(checked ? 'still unknown' : 'not checked');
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
          Find the receipt of this call {target === undefined ? 'at the target' : 'at '}
          {target === undefined ? null : <Text>{target}</Text>}. Its key there is the call ID{' '}
          <ShortId id={call.call_id} />, in full under “Recorded facts”. Recording the outcome sends
          nothing to the target.
        </p>
        <p className="muted">
          No receipt? Leave this open. Aegis keeps new changes to <Text>{call.resource}</Text>{' '}
          blocked.
        </p>
      </div>
      <form className="reconcile" onSubmit={submit} noValidate>
        <fieldset data-invalid={tried && effect === null ? true : undefined}>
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
                <OutcomeGlyph form={each.form} />
                {each.label}
              </label>
            ))}
          </div>
          {tried && effect === null ? (
            <p className="field-error">Choose what the receipt shows.</p>
          ) : null}
        </fieldset>
        <InputField
          label="Receipt reference"
          hint="Its ID at the target, never its content."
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
        <Button type="submit" tone="primary" ref={opener}>
          Record the outcome
        </Button>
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
