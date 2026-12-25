import type { RefObject } from 'react';
import type { PolicyChange } from '../../api/types.ts';
import { Button } from '../../components/Button.tsx';
import { ConfirmButton, Dialog } from '../../components/Dialog.tsx';
import { Text } from '../../components/Text.tsx';
import { ChangeEntries } from './PolicyChanges.tsx';

interface PublishDialogProps {
  changes: PolicyChange[];
  active: string;
  busy: boolean;
  returnFocus: RefObject<HTMLElement | null>;
  onCancel: () => void;
  onConfirm: () => void;
}

export function PublishDialog({
  changes,
  active,
  busy,
  returnFocus,
  onCancel,
  onConfirm,
}: PublishDialogProps) {
  const wider = changes.filter((change) => change.widens);
  return (
    <Dialog
      title={wider.length > 0 ? 'Publish and give more access?' : 'Publish this policy?'}
      onClose={onCancel}
      returnFocus={returnFocus}
      dismissible={!busy}
    >
      <p>
        It replaces <Text>{active}</Text> at once, for every agent. It also cancels every open
        review.
      </p>
      {changes.length > 0 ? (
        <ChangeEntries changes={changes} />
      ) : (
        <p>No agent gets a different decision than before.</p>
      )}
      <div className="dialog-actions">
        <Button onClick={onCancel} disabled={busy}>
          Cancel
        </Button>
        <ConfirmButton
          tone={wider.length > 0 ? 'strong' : 'primary'}
          busy={busy}
          onClick={onConfirm}
        >
          {busy ? 'Publishing' : 'Publish'}
        </ConfirmButton>
      </div>
    </Dialog>
  );
}
