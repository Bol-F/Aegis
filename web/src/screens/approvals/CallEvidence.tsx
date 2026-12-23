import { useId, useState } from 'react';
import { CHECK_MS } from '../../check.ts';
import { Button } from '../../components/Button.tsx';
import { EvidenceLedger } from '../../components/EvidenceLedger.tsx';
import { LoadError, Loading, StaleNotice } from '../../components/Notice.tsx';
import { outcomeLabel } from '../../labels.ts';
import { useResource } from '../../resource.ts';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi } from '../../session.tsx';

const POLL_MS = 2000;

/** Opens on the page of the review, so the clock and the form stay where they are. */
export function CallEvidence({ callId }: { callId: string }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  return (
    <div className="review-evidence">
      <Button
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={() => {
          setOpen(!open);
        }}
      >
        {open ? 'Hide safe evidence' : 'Show safe evidence'}
      </Button>
      {open ? (
        <div id={id}>
          <Evidence callId={callId} />
        </div>
      ) : null}
    </div>
  );
}

function Evidence({ callId }: { callId: string }) {
  const api = useApi();
  const call = useResource(
    `call:${callId}`,
    (read) => api.call(callId, read),
    (data) => (data && outcomeLabel(data.state, data.reason).final ? CHECK_MS : POLL_MS),
  );
  if (!call.data) {
    return call.error ? (
      <LoadError error={call.error} onRetry={() => void call.refresh()} />
    ) : (
      <Loading what="the evidence of this call" />
    );
  }
  return (
    <>
      <StaleNotice of={call} what="This evidence" />
      <EvidenceLedger call={call.data} />
      <p>
        <Link to={paths.call(callId)}>Open the page of this call</Link>
      </p>
    </>
  );
}
