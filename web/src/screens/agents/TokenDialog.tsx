import type { RefObject } from 'react';
import type { IssuedCredential } from '../../api/types.ts';
import { CopyButton } from '../../components/CopyButton.tsx';
import { ConfirmButton, Dialog } from '../../components/Dialog.tsx';
import { Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { RequestExample } from './RequestExample.tsx';

interface TokenDialogProps {
  /** Held by the caller in component state, and dropped when this closes. */
  issued: IssuedCredential;
  returnFocus: RefObject<HTMLElement | null>;
  onClose: () => void;
}

export function TokenDialog({ issued, returnFocus, onClose }: TokenDialogProps) {
  const until = issued.agent.credentials.find(({ state }) => state === 'active')?.renewable_until;
  return (
    <Dialog
      title="Copy this token now"
      onClose={onClose}
      returnFocus={returnFocus}
      dismissible={false}
    >
      <p>
        This is the credential of <Text>{issued.agent.name}</Text>. Aegis shows it once and cannot
        show it again. If you lose it, rotate the credential to get a new one.
      </p>
      <p className="token" data-testid="agent-token" tabIndex={0} aria-label="Agent token">
        {issued.token}
      </p>
      <p className="muted">
        It works until <DateTime value={issued.expires_at} />.
        {until ? (
          <>
            {' '}
            The agent can renew it itself, but no token works after <DateTime value={until} />.
          </>
        ) : null}{' '}
        Store it where only the agent can read it.
      </p>
      <details className="disclosure">
        <summary>How the agent sends a request</summary>
        <RequestExample />
      </details>
      <div className="dialog-actions">
        <CopyButton value={issued.token} label="Copy token" />
        {/* Nobody can see the token again after this. */}
        <ConfirmButton tone="primary" onClick={onClose}>
          I stored it, close
        </ConfirmButton>
      </div>
    </Dialog>
  );
}
