import { flushSync } from 'react-dom';
import { useEffect, useEffectEvent, useId, useReducer, useRef, useState, type Ref } from 'react';
import { describeError, isUncertain } from '../../api/errors.ts';
import type { Approval, Vote, VoteReason } from '../../api/types.ts';
import { useAnnounce, useAnnounceChange } from '../../components/Announcer.tsx';
import { Button } from '../../components/Button.tsx';
import { Crossing } from '../../components/Crossing.tsx';
import { Decision } from '../../components/Decision.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { SelectField } from '../../components/Field.tsx';
import { useFocusRescue, useLeavingFocus } from '../../components/focus.ts';
import { Icon } from '../../components/Icon.tsx';
import { AskedTo } from '../../components/Journey.tsx';
import { ActionError, LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Outcome } from '../../components/Outcome.tsx';
import { Heading, Page, PageState, Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { ClockTime, DateTime } from '../../components/Time.tsx';
import { TimeLeft } from '../../components/TimeLeft.tsx';
import { UnknownBefore } from '../../components/UnknownOf.tsx';
import { visible } from '../../components/visible.ts';
import { useNow, useServerNow } from '../../connection.ts';
import {
  answer,
  approvalStateText,
  cannotVoteText,
  changeText,
  fieldLabel,
  fieldValue,
  outcomeLabel,
  reviewEndText,
  shortId,
  toolWords,
  voteReasonText,
} from '../../labels.ts';
import { isLate } from '../../late.ts';
import { useOwnChanges } from '../../ownChanges.ts';
import { useResource } from '../../resource.ts';
import { isCut, OPEN_LIMIT } from '../../reviewCount.ts';
import { useOpenReviews } from '../../ReviewWatch.tsx';
import { BackLink, Link } from '../../router.tsx';
import { canOpen, paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { ticketLink } from '../../ticket.ts';
import { toMillis } from '../../time.ts';
import { CallEvidence } from './CallEvidence.tsx';
import { ChangeList } from './ChangeList.tsx';
import {
  describeChanges,
  fittingReason,
  idle,
  isOpen,
  mayOffer,
  reasonsFor,
  resourceOf,
  stillTrue,
  voteReducer,
  type VoteAction,
  type VoteNote,
  type VoteState,
} from './vote.ts';
import { VoteDialog } from './VoteDialog.tsx';

const POLL_MS = 2000;

export function ApprovalScreen({ id }: { id: string }) {
  const api = useApi();
  const now = useNow();
  const [vote, dispatch] = useReducer(voteReducer, idle);
  const approval = useResource(
    `approval:${id}`,
    (read) => api.approval(id, read),
    (data) =>
      data &&
      data.state !== 'pending' &&
      data.state !== 'approved' &&
      outcomeLabel(data.call_state, data.call_reason).final
        ? null
        : POLL_MS,
  );
  const back = <BackLink fallback={paths.approvals()} />;
  const documentTitle = `Review ${shortId(id)}`;

  if (!approval.data) {
    return (
      <Page
        documentTitle={documentTitle}
        back={back}
        heading={
          <>
            Review <Code>{shortId(id)}</Code>
          </>
        }
      >
        {approval.error ? (
          <PageState>
            <LoadError error={approval.error} onRetry={() => void approval.refresh()} />
          </PageState>
        ) : (
          <PageState>
            <Loading what="this review" />
          </PageState>
        )}
      </Page>
    );
  }

  const data = approval.data;
  const words = toolWords(data.tool);
  const outcome = outcomeLabel(data.call_state, data.call_reason);
  // A vote without an answer may have changed what this page still shows.
  const lost = vote.step === 'resolving';
  const current = !approval.error && !isLate(approval, now);
  return (
    <Page
      documentTitle={documentTitle}
      back={back}
      heading={
        <>
          <Text>{data.agent}</Text> {isOpen(data) ? 'asks' : 'asked'} to{' '}
          {words ? words.verb : 'run'}{' '}
          {words ? null : (
            <>
              <Text>{data.tool}</Text> on{' '}
            </>
          )}
          <Text>{resourceOf(data)}</Text>
        </>
      }
    >
      <StaleNotice of={approval} />
      <div className="two-sides review">
        <Crossing track={outcome.track} form={outcome.form}>
          <p>
            <Text>{data.agent}</Text>{' '}
            <span>
              asked at <ClockTime value={data.created_at} /> UTC
            </span>
          </p>
          <ReviewStatus
            approval={data}
            lost={lost}
            current={current}
            asking={vote.step === 'confirming'}
          />
          <p>
            <Text>{data.target_label}</Text>{' '}
            <span>
              <Code>{data.integration_id}</Code>
            </span>
          </p>
        </Crossing>
        <ReviewFacts approval={data} />
        <Beyond approval={data} lost={lost} sending={vote.step === 'sending'} current={current} />
        <VotePanel
          approval={data}
          state={vote}
          dispatch={dispatch}
          onRecord={approval.replace}
          onExpire={() => void approval.refresh({ background: true })}
        />
      </div>
    </Page>
  );
}

interface ReviewStatusProps extends BeyondProps {
  /** The dialog is open. It says by itself that the review ended. */
  asking: boolean;
}

function ReviewStatus({ approval, lost, current, asking }: ReviewStatusProps) {
  // Whoever changed the state, it is said once and focus stays where it is.
  useAnnounceChange(visible(reviewEndText(approval)), asking);
  if (approval.state !== 'pending') {
    return (
      <p className="review-status">
        <strong>{approvalStateText(approval)}</strong>
        {approval.state === 'approved' ? (
          <span>
            Can be used until <ClockTime value={approval.expires_at} /> UTC,{' '}
            <TimeLeft expiresAt={approval.expires_at} spelled />
          </span>
        ) : null}
      </p>
    );
  }
  return (
    <p className="review-status">
      <Decision value="require_approval" />
      <strong>
        {lost
          ? 'Your vote is not confirmed'
          : current
            ? 'No action sent'
            : 'No action sent when last checked'}
      </strong>
      <span className="review-expiry">
        Expires <ClockTime value={approval.expires_at} /> UTC
      </span>
    </p>
  );
}

/** What is changed, where, and how long is left. It stays beside the controls. */
function DecisionBar({ approval }: { approval: Approval }) {
  return (
    <dl className="decision-bar">
      <div className="decision-bar-time">
        <dt>Time left</dt>
        <dd>
          <TimeLeft expiresAt={approval.expires_at} spelled />{' '}
          <span className="decision-bar-more">
            to decide <span className="decision-bar-note">The agent must send it by then too.</span>
          </span>
        </dd>
      </div>
      <div className="decision-bar-change">
        <dt>Change</dt>
        <dd>
          <AskedTo tool={approval.tool} resource={approval.resource} />
        </dd>
      </div>
      <div className="decision-bar-target">
        <dt>Target</dt>
        <dd>
          <Text>{approval.target_label}</Text>
        </dd>
      </div>
    </dl>
  );
}

function ReviewFacts({ approval }: { approval: Approval }) {
  const me = useMe();
  const ticket = ticketLink(approval.ticket_url);
  const words = toolWords(approval.tool);
  return (
    <div className="review-request">
      <Section
        title={isOpen(approval) ? 'What you are deciding' : 'The request'}
        actions={
          // Why the agent asks stands only there.
          ticket === null ? null : (
            <a className="button" href={ticket} target="_blank" rel="noopener noreferrer">
              Open the ticket at its source (new tab)
            </a>
          )
        }
      >
        <p className="muted review-source">
          {ticket === null ? '' : 'Why the agent asks stands only in the ticket. '}
          The agent named this change. Aegis checked the form of its values, not whether they fit
          the ticket.
        </p>
        <Facts>
          <Fact label="Change">
            <strong>
              <Text>{changeText(approval)}</Text>
            </strong>
          </Fact>
          {Object.entries(approval.facts).map(([name, value]) => (
            <Fact key={name} label={fieldLabel(name)}>
              <Text>{fieldValue(value)}</Text>
              {name === 'expected_version' ? (
                <span className="fact-note">At any other version the target refuses it.</span>
              ) : null}
            </Fact>
          ))}
          <Fact label="Destination">
            <Text>{approval.target_label}</Text>, <Code>{approval.integration_id}</Code> revision{' '}
            {approval.integration_revision}
          </Fact>
          <Fact label="Operation">
            {words ? words.operation : 'Run a tool'} (<Code>{approval.tool}</Code>)
          </Fact>
          <Fact label="Valid for">This call once</Fact>
        </Facts>
        <Facts>
          <Fact label="Requester">
            <Text>{approval.agent}</Text>
            <UnknownBefore agent={approval.agent} call={approval.call_id} />
          </Fact>
          <Fact label="Owner">
            <Text>{approval.owner}</Text>
          </Fact>
          <Fact label="Requested">
            <DateTime value={approval.created_at} />
          </Fact>
          <Fact label="Policy">
            {canOpen('policies', me) ? (
              <Link to={paths.policy(approval.policy_revision)}>
                <Code>{approval.policy_revision}</Code>
              </Link>
            ) : (
              <Code>{approval.policy_revision}</Code>
            )}
            , rule <Code>{approval.matched_rule}</Code>
          </Fact>
        </Facts>
      </Section>
      {canOpen('call', me) ? <CallEvidence callId={approval.call_id} /> : null}
    </div>
  );
}

interface BeyondProps {
  approval: Approval;
  /** A vote was sent, and nobody knows yet what became of it. */
  lost: boolean;
  /** False while Aegis does not answer, because the call may have gone on. */
  current: boolean;
}

/** What the target got, or what it would get after each decision. */
function Beyond({ approval, lost, sending, current }: BeyondProps & { sending: boolean }) {
  const over = toMillis(approval.expires_at) <= useServerNow();
  const nothingYet = current ? 'Nothing sent yet' : 'Nothing sent when last checked';
  const call = { state: approval.call_state, reason: approval.call_reason };
  if (approval.state !== 'pending') {
    const { form, track } = outcomeLabel(call.state, call.reason);
    return (
      <div className="beyond" data-form={form}>
        <h2>
          {track === 'held' ? (
            nothingYet
          ) : track === 'stopped' ? (
            'Nothing sent'
          ) : (
            <Outcome state={call.state} reason={call.reason} full />
          )}
        </h2>
        <p>{answer(call).detail}</p>
      </div>
    );
  }
  if (lost || (over && sending)) {
    return (
      <div className="beyond">
        <h2>Not known now</h2>
        <p>
          Nothing was sent before your vote. If Aegis recorded an approval, the agent may have used
          it.
        </p>
      </div>
    );
  }
  if (over) {
    return (
      <div className="beyond">
        <h2>Nothing sent when last checked</h2>
        <p>The time to decide is over, so nobody can approve this request any more.</p>
      </div>
    );
  }
  const you = approval.can_vote;
  return (
    <div className="beyond">
      <h2>{nothingYet}</h2>
      <ul>
        <li>
          <Icon name="approved" />
          <div>
            <h3>{you ? 'If you approve' : 'If it is approved'}</h3>
            <p>
              The agent may make this change once, before <ClockTime value={approval.expires_at} />{' '}
              UTC.
            </p>
          </div>
        </li>
        <li>
          <Icon name="rejected" />
          <div>
            <h3>
              {you ? 'If you reject, or time runs out' : 'If it is rejected, or time runs out'}
            </h3>
            <p>Nothing is sent. The agent must ask again.</p>
          </div>
        </li>
      </ul>
    </div>
  );
}

interface VotePanelProps {
  approval: Approval;
  state: VoteState;
  dispatch: (action: VoteAction) => void;
  onRecord: (approval: Approval) => void;
  onExpire: () => void;
}

function VotePanel({ approval, state, dispatch, onRecord, onExpire }: VotePanelProps) {
  const api = useApi();
  const me = useMe();
  const own = useOwnChanges();
  const now = useServerNow();
  const [vote, setVote] = useState<Vote | null>(null);
  const [reason, setReason] = useState<VoteReason | ''>('');
  const [missing, setMissing] = useState<'vote' | 'reason' | null>(null);
  // A phone has no room for the facts and the form at once, so there it unfolds.
  const [unfolded, setUnfolded] = useState(false);
  const opener = useRef<HTMLElement | null>(null);
  const result = useRef<HTMLDivElement>(null);
  const firstChoice = useRef<HTMLInputElement>(null);
  const reasonField = useRef<HTMLSelectElement>(null);
  const ending = useRef<HTMLHeadingElement>(null);
  const missingVoteId = useId();
  const formId = useId();

  const latest = state.step === 'idle' ? state.note : null;
  const note = latest !== null && stillTrue(latest, approval, now) ? latest : null;
  const expiredHere = approval.state === 'pending' && toMillis(approval.expires_at) <= now;
  const busy = state.step === 'checking' || state.step === 'sending';
  const offer = mayOffer(approval, state, now);

  const expire = useEffectEvent(onExpire);
  useEffect(() => {
    if (expiredHere) expire();
  }, [expiredHere]);

  // Someone else can end the review while this person fills in the form, and the
  // agent can use an approval while they read the result of their vote.
  const region = useFocusRescue(
    approval.state !== 'pending' && state.step === 'idle' && note === null,
    () => ending.current,
  );

  // The controls that had focus are gone after a vote, so show its result.
  useEffect(() => {
    if (note) result.current?.focus();
  }, [note]);

  function choose(next: Vote) {
    setVote(next);
    setReason(fittingReason(next, reason));
    setMissing(null);
  }

  function unfold() {
    flushSync(() => {
      setUnfolded(true);
    });
    // The choices open where the button was, so the request behind them stays.
    firstChoice.current?.focus({ preventScroll: true });
  }

  async function ask(button: HTMLElement) {
    if (vote === null) {
      setMissing('vote');
      firstChoice.current?.focus();
      return;
    }
    if (reason === '') {
      setMissing('reason');
      reasonField.current?.focus();
      return;
    }
    opener.current = button;
    dispatch({ type: 'ask', vote });
    try {
      const record = await api.approval(approval.id);
      const changes = describeChanges(approval, record);
      onRecord(record);
      dispatch({ type: 'checked', reason, record, changes });
    } catch (error) {
      dispatch({ type: 'check-failed', error });
    }
  }

  async function send() {
    if (state.step !== 'confirming') return;
    const { record } = state;
    dispatch({ type: 'send' });
    own.add(record.call_id);
    try {
      onRecord(await api.vote(record.id, record.etag, state.vote, state.reason));
      dispatch({ type: 'accepted' });
    } catch (error) {
      if (isUncertain(error)) {
        dispatch({ type: 'lost' });
        await resolve();
        return;
      }
      let changes: ReturnType<typeof describeChanges> = [];
      try {
        const observed = await api.approval(record.id);
        changes = describeChanges(record, observed);
        onRecord(observed);
      } catch {
        // The refusal itself is certain. The regular refresh will catch up.
      }
      dispatch({ type: 'refused', error, changes });
    }
  }

  /** Asks the server what it has. Never repeats the vote. */
  async function resolve() {
    try {
      const record = await api.approval(approval.id);
      onRecord(record);
      dispatch({ type: 'resolved', record, reviewer: me.display_name });
    } catch {
      dispatch({ type: 'still-lost' });
    }
  }

  return (
    <div
      className="vote-panel"
      data-offer={offer && note === null}
      data-unfolded={unfolded}
      {...region}
    >
      {approval.state === 'pending' ? <DecisionBar approval={approval} /> : null}
      {offer ? (
        <div className="vote-unfold">
          {unfolded ? (
            <Button
              tone="quiet"
              icon="close"
              label="hidden"
              aria-expanded
              aria-controls={formId}
              onClick={() => {
                setUnfolded(false);
              }}
            >
              Hide the decision
            </Button>
          ) : (
            <Button tone="primary" aria-expanded={false} aria-controls={formId} onClick={unfold}>
              Decide
            </Button>
          )}
        </div>
      ) : null}
      {note ? (
        <div ref={result} tabIndex={-1} className="vote-result">
          <VoteResult note={note} approval={approval} />
        </div>
      ) : null}
      {state.step === 'resolving' ? (
        <Notice tone="warn" title="The answer to your vote was lost" role="alert">
          <p>
            Your vote may have been recorded. You cannot vote again until Aegis says what it has.
          </p>
          {state.failed ? (
            <Button onClick={() => void resolve()}>Check the review again</Button>
          ) : (
            <p>Checking the review now.</p>
          )}
        </Notice>
      ) : null}
      {approval.state === 'pending' ? null : (
        <>
          <NextReview after={approval.id} />
          <Decided approval={approval} headingRef={ending} />
        </>
      )}
      {/* A vote that is on its way can still have arrived in time. */}
      {expiredHere && state.step !== 'resolving' && state.step !== 'sending' ? (
        <TimeIsOver asking={state.step === 'confirming'} />
      ) : null}
      {approval.state === 'pending' && !approval.can_vote ? (
        <Notice title="You cannot decide this review">
          <p>{cannotVoteText(approval.cannot_vote_reason)}</p>
        </Notice>
      ) : null}
      {offer ? (
        <div className="vote-form" id={formId}>
          <Heading depth={2} className="visually-hidden">
            Your decision
          </Heading>
          <fieldset
            className="vote-choices"
            disabled={busy}
            aria-describedby={missing === 'vote' ? missingVoteId : undefined}
          >
            <legend>What do you decide?</legend>
            <label className="choice">
              <input
                ref={firstChoice}
                type="radio"
                name="vote"
                checked={vote === 'reject'}
                onChange={() => {
                  choose('reject');
                }}
              />
              Reject request
            </label>
            <label className="choice">
              <input
                type="radio"
                name="vote"
                checked={vote === 'approve'}
                onChange={() => {
                  choose('approve');
                }}
              />
              Approve this exact change
            </label>
            {missing === 'vote' ? (
              <p className="field-error" id={missingVoteId}>
                Choose a decision first.
              </p>
            ) : null}
          </fieldset>
          <SelectField
            ref={reasonField}
            label="Review reason"
            hint="Aegis records it with your name."
            required
            disabled={busy || vote === null}
            value={reason}
            error={missing === 'reason' ? 'Select a reason first.' : null}
            onChange={(event) => {
              setReason(event.target.value as VoteReason | '');
              setMissing(null);
            }}
          >
            <option value="">
              {vote === null ? 'Choose a decision first' : 'Select review reason'}
            </option>
            {vote === null
              ? null
              : reasonsFor(vote).map(([code, text]) => (
                  <option key={code} value={code}>
                    {text}
                  </option>
                ))}
          </SelectField>
          <Button
            tone={vote === null || reason === '' ? 'waiting' : 'primary'}
            disabled={busy}
            onClick={(event) => void ask(event.currentTarget)}
          >
            Continue
          </Button>
          <p className="vote-hint">
            {state.step === 'checking'
              ? 'Reading the current record first.'
              : vote === null
                ? 'Choose a decision and a reason first.'
                : reason === ''
                  ? 'Now select a reason.'
                  : 'You confirm on the next step.'}
            {vote === 'approve' && state.step !== 'checking' ? (
              <span className="vote-hint-more">
                {' '}
                If the agent does not come back in time, nothing is sent.
              </span>
            ) : null}
          </p>
        </div>
      ) : null}
      {state.step === 'confirming' || state.step === 'sending' ? (
        <VoteDialog
          vote={state.vote}
          reason={state.reason}
          record={state.record}
          latest={approval}
          changes={state.changes}
          sending={state.step === 'sending'}
          returnFocus={opener}
          onCancel={() => {
            dispatch({ type: 'cancel' });
          }}
          onConfirm={() => void send()}
        />
      ) : null}
    </div>
  );
}

function TimeIsOver({ asking }: { asking: boolean }) {
  const announce = useAnnounce();
  const [said] = useState(asking);
  useEffect(() => {
    if (!said) announce('The time to decide is over.');
  }, [announce, said]);
  return (
    <Notice tone="warn" title="The time to decide is over">
      <p>Aegis is confirming that this review expired. The agent must ask again.</p>
    </Notice>
  );
}

/** The way on for a reviewer. Nobody else decides anything after this. */
function NextReview({ after }: { after: string }) {
  const reviewer = useMe().roles.includes('reviewer');
  const reviews = useOpenReviews();
  const now = useServerNow();
  if (!reviewer || reviews.data === undefined) return null;
  const next = reviews.data.find(
    (each) => each.id !== after && isOpen(each) && toMillis(each.expires_at) > now,
  );
  if (next !== undefined) return <NextLink next={next} />;
  if (reviews.error) return null;
  return isCut(reviews.data) ? (
    <p>
      None of the {OPEN_LIMIT} listed requests waits for your decision. Others may wait behind them.{' '}
      <Link to={paths.approvals()}>See the queue</Link>
    </p>
  ) : (
    <p>No other request waits for your decision.</p>
  );
}

function NextLink({ next }: { next: Approval }) {
  const region = useLeavingFocus<HTMLParagraphElement>();
  return (
    <p className="next-review" ref={region}>
      <Link className="button" to={paths.approval(next.id)}>
        <span>
          Next review: <AskedTo tool={next.tool} resource={next.resource} />
        </span>
      </Link>
      <TimeLeft expiresAt={next.expires_at} spelled />
    </p>
  );
}

function VoteResult({ note, approval }: { note: VoteNote; approval: Approval }) {
  switch (note.kind) {
    case 'recorded':
      return (
        <Notice title="Your vote is recorded">
          <p>
            {approval.state === 'rejected'
              ? 'The request ended. Nothing was sent.'
              : 'Nothing was sent yet. The original agent must come back before the review expires.'}
          </p>
        </Notice>
      );
    case 'lost-recorded':
      return (
        <Notice title="The answer was lost, but your vote is recorded">
          <p>Aegis shows your vote below.</p>
        </Notice>
      );
    case 'lost-open':
      return (
        <Notice tone="warn" title="The answer was lost, and Aegis has no vote">
          <p>This review is still open. You can decide it again.</p>
        </Notice>
      );
    case 'lost-ended':
      return (
        <Notice tone="warn" title="The answer was lost, and your approval ended unused">
          <p>Aegis recorded your approval. It ended before the agent used it. Nothing was sent.</p>
        </Notice>
      );
    case 'lost-other':
      return (
        <Notice tone="warn" title="The answer was lost, and the review ended another way">
          <p>Your vote does not count. See what Aegis shows below.</p>
        </Notice>
      );
    case 'closed-first':
      return (
        <Notice tone="warn" title="This review changed before you could decide it">
          <ChangeList changes={note.changes} />
        </Notice>
      );
    case 'check-failed':
      return <ActionError error={note.error} />;
    case 'refused': {
      const text = describeError(note.error);
      return (
        <Notice tone="warn" title={`${text.title}. Your vote was not recorded.`}>
          {note.changes.length > 0 ? <ChangeList changes={note.changes} /> : <p>{text.detail}</p>}
          {approval.state === 'pending' && approval.can_vote ? (
            <p>Read the current values, then decide again.</p>
          ) : null}
        </Notice>
      );
    }
  }
}

function Decided({
  approval,
  headingRef,
}: {
  approval: Approval;
  headingRef: Ref<HTMLHeadingElement>;
}) {
  return (
    <Section title="What happened to this review" headingRef={headingRef}>
      <Facts>
        <Fact label="Review">
          {approval.state === 'consumed' ? 'Approval used' : approvalStateText(approval)}
        </Fact>
        <Fact label="Decided by">
          {approval.reviewer === null ? 'No one' : <Text>{approval.reviewer}</Text>}
        </Fact>
        {approval.vote_reason === null ? null : (
          <Fact label="Reason">
            <Text>{voteReasonText(approval.vote_reason)}</Text>
          </Fact>
        )}
        {approval.voted_at === null ? null : (
          <Fact label="Decided at">
            <DateTime value={approval.voted_at} />
          </Fact>
        )}
      </Facts>
    </Section>
  );
}
