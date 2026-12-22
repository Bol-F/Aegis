import { useLayoutEffect, useRef, type RefObject } from 'react';
import type { Approval, Vote, VoteReason } from '../../api/types.ts';
import { Button } from '../../components/Button.tsx';
import { Dialog } from '../../components/Dialog.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { Notice } from '../../components/Notice.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { useServerNow } from '../../connection.ts';
import { changeText, fieldLabel, fieldValue, reviewEndText, voteReasonText } from '../../labels.ts';
import { toMillis } from '../../time.ts';
import { ChangeList } from './ChangeList.tsx';
import { TimeLeft } from './TimeLeft.tsx';
import { resourceOf, type Change } from './vote.ts';

interface VoteDialogProps {
  vote: Vote;
  reason: VoteReason;
  /** The record that this vote is about. */
  record: Approval;
  /** The newest record known. Someone else may have ended the review. */
  latest: Approval;
  changes: Change[];
  sending: boolean;
  returnFocus: RefObject<HTMLElement | null>;
  onCancel: () => void;
  onConfirm: () => void;
}

export function VoteDialog({
  vote,
  reason,
  record,
  latest,
  changes,
  sending,
  returnFocus,
  onCancel,
  onConfirm,
}: VoteDialogProps) {
  const expired = toMillis(record.expires_at) <= useServerNow();
  // While the vote is on its way, a closed record may show this very vote.
  const ended = !sending && latest.state !== 'pending';
  const closed = ended || (expired && !sending);
  const cancel = useRef<HTMLButtonElement>(null);
  const confirm = useRef<HTMLButtonElement>(null);

  // A disabled button cannot hold focus, so hand it to the one that still works.
  useLayoutEffect(() => {
    if (closed && document.activeElement === confirm.current) cancel.current?.focus();
  }, [closed]);

  return (
    <Dialog
      title={vote === 'approve' ? 'Approve this exact change?' : 'Reject this request?'}
      onClose={onCancel}
      returnFocus={returnFocus}
      dismissible={!sending}
    >
      {changes.length > 0 ? (
        <Notice tone="warn" title="This record changed while you were reading it">
          <ChangeList changes={changes} />
        </Notice>
      ) : null}
      <Facts>
        <Fact label="Destination">
          <Text>{record.target_label}</Text>, <Code>{record.integration_id}</Code> revision{' '}
          {record.integration_revision}
        </Fact>
        <Fact label="Resource">
          <Text>{resourceOf(record)}</Text>
        </Fact>
        <Fact label="Change">
          <Text>{changeText(record)}</Text>
        </Fact>
        {Object.entries(record.facts)
          .filter(([, value]) => value !== resourceOf(record))
          .map(([name, value]) => (
            <Fact key={name} label={fieldLabel(name)}>
              <Text>{fieldValue(value)}</Text>
            </Fact>
          ))}
        <Fact label="Your reason">{voteReasonText(reason)}</Fact>
        {ended ? null : (
          <Fact label="Time left">
            <TimeLeft expiresAt={record.expires_at} />
          </Fact>
        )}
      </Facts>
      {ended ? (
        <Notice tone="warn" title="You can no longer decide this review" role="alert">
          <p>
            <Text>{reviewEndText(latest)}</Text>
          </p>
        </Notice>
      ) : (
        <p className="muted">
          {vote === 'approve'
            ? 'This sends nothing to the target. It lets the original agent make this one change before the review expires.'
            : 'This ends the request. The agent must ask again to try later.'}
        </p>
      )}
      {expired && !ended ? (
        <p className="field-error" role="alert">
          The review expired. You can no longer decide it.
        </p>
      ) : null}
      <div className="dialog-actions">
        <Button ref={cancel} onClick={onCancel} disabled={sending}>
          {closed ? 'Close' : 'Cancel'}
        </Button>
        <Button
          ref={confirm}
          tone={vote === 'approve' ? 'primary' : 'strong'}
          onClick={onConfirm}
          busy={sending}
          disabled={expired || ended}
        >
          {sending
            ? 'Recording your vote'
            : vote === 'approve'
              ? 'Approve this exact change'
              : 'Reject request'}
        </Button>
      </div>
    </Dialog>
  );
}
