import { useEffect, useState } from 'react';
import { useAnnounce } from '../../components/Announcer.tsx';
import { Button } from '../../components/Button.tsx';
import { Notice } from '../../components/Notice.tsx';
import { Text } from '../../components/Text.tsx';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useDrafts, useDraftStore } from './drafts.ts';

/** Says what became of a draft after the session of this tab changed. */
export function LostDraftNotice() {
  const announce = useAnnounce();
  const [read, setRead] = useState(false);
  useEffect(() => {
    announce('An unpublished policy draft was cleared.');
  }, [announce]);
  if (read) return null;
  return (
    <Notice tone="warn" title="An unpublished policy draft was cleared">
      <p>The session in this tab changed, and a draft ends with its session.</p>
      <Button
        onClick={() => {
          setRead(true);
          document.querySelector<HTMLElement>('h1')?.focus();
        }}
      >
        Dismiss
      </Button>
    </Notice>
  );
}

/** Reminds of drafts that were left unpublished earlier in this session. */
export function DraftNotice({ revision }: { revision?: string }) {
  const store = useDraftStore();
  const drafts = useDrafts();
  const announce = useAnnounce();
  const shown = drafts.filter((draft) => revision === undefined || draft.revision === revision);
  return shown.map((draft) => (
    <Notice
      key={`${draft.revision}/${draft.intent}`}
      tone="warn"
      title="You have an unpublished draft"
    >
      <p>
        It starts from <Text>{draft.revision}</Text> and changes nothing yet. This tab keeps it
        until you sign out or reload.
      </p>
      <div className="notice-actions">
        <Link className="button" to={`${paths.policy(draft.revision)}?mode=${draft.intent}`}>
          Continue the draft
        </Link>
        <Button
          tone="quiet"
          onClick={() => {
            store.discard(draft.revision, draft.intent);
            announce('Draft discarded.');
            document.querySelector<HTMLElement>('h1')?.focus();
          }}
        >
          Discard the draft
        </Button>
      </div>
    </Notice>
  ));
}
