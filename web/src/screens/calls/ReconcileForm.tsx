import { useState, type SubmitEvent } from 'react';
import { isUncertain, statusOf } from '../../api/errors.ts';
import type { CallDetail, ReconcileEffect } from '../../api/types.ts';
import { Button } from '../../components/Button.tsx';
import { InputField } from '../../components/Field.tsx';
import { ActionError, Notice } from '../../components/Notice.tsx';
import { Section } from '../../components/Page.tsx';
import { useApi } from '../../session.tsx';

const RECEIPT = /^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$/;

interface ReconcileFormProps {
  callId: string;
  onChanged: (call: CallDetail) => void;
}

/** Records what a receipt shows. Nothing here can send the request again. */
export function ReconcileForm({ callId, onChanged }: ReconcileFormProps) {
  const api = useApi();
  const [effect, setEffect] = useState<ReconcileEffect | null>(null);
  const [receipt, setReceipt] = useState('');
  const [tried, setTried] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [unclear, setUnclear] = useState(false);

  const receiptOk = RECEIPT.test(receipt);

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    setTried(true);
    if (effect === null || !receiptOk) return;
    setBusy(true);
    setFailure(null);
    setUnclear(false);
    try {
      onChanged(await api.reconcile(callId, effect, receipt));
    } catch (error) {
      if (isUncertain(error) || statusOf(error) === 409) {
        // The record may have been written. Look before offering the form again.
        try {
          onChanged(await api.call(callId));
        } catch {
          // Keep the form values. The next check decides.
        }
        setUnclear(isUncertain(error));
      }
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Section title="Record the outcome">
      <form className="reconcile" onSubmit={(event) => void submit(event)} noValidate>
        <p>
          Look up this call at the target and find its receipt. Then record what the receipt shows.
          This sends nothing to the target.
        </p>
        <fieldset disabled={busy} data-invalid={tried && effect === null ? true : undefined}>
          <legend>What does the receipt show?</legend>
          <label className="choice">
            <input
              type="radio"
              name="effect"
              checked={effect === 'effect_confirmed'}
              onChange={() => {
                setEffect('effect_confirmed');
              }}
            />
            It happened
          </label>
          <label className="choice">
            <input
              type="radio"
              name="effect"
              checked={effect === 'no_effect'}
              onChange={() => {
                setEffect('no_effect');
              }}
            />
            Nothing happened
          </label>
          {tried && effect === null ? (
            <p className="field-error">Choose what the receipt shows.</p>
          ) : null}
        </fieldset>
        <InputField
          label="Receipt reference"
          hint="The ID of the receipt at the target. Do not paste receipt content."
          maxLength={128}
          disabled={busy}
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
        {unclear ? (
          <Notice tone="warn" title="The answer was lost" role="alert">
            <p>
              The server still shows this call as unknown. Your record may arrive late. Reload
              before you try again.
            </p>
          </Notice>
        ) : failure ? (
          <ActionError error={failure} />
        ) : null}
        <Button type="submit" tone="primary" busy={busy}>
          {busy ? 'Recording' : 'Record outcome'}
        </Button>
      </form>
    </Section>
  );
}
