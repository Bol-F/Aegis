import { useEffect, useState, type SubmitEvent } from 'react';
import { flushSync } from 'react-dom';
import { reasonOf } from '../../api/errors.ts';
import type { SessionInfo } from '../../api/types.ts';
import { Button } from '../../components/Button.tsx';
import { InputField } from '../../components/Field.tsx';
import { focusFirstError } from '../../components/focus.ts';
import { ActionError, LoadError, Loading, Notice } from '../../components/Notice.tsx';
import { Code } from '../../components/Text.tsx';
import { lookup } from '../../lookup.ts';
import { rememberReturnPath } from '../../returnPath.ts';
import { useApi, useSession } from '../../session.tsx';
import type { SignedOutNotice } from '../../sessionStore.ts';
import { SignInFrame } from './SignInFrame.tsx';

const providerErrors: Record<string, string> = {
  access_denied: 'The identity provider refused the sign-in.',
  unknown_subject:
    'Your account is not set up in Aegis. Only the people who run its server can add you.',
  no_membership:
    'Your account is not set up in Aegis. Only the people who run its server can add you.',
  invalid_state: 'The sign-in took too long or was started in another tab. Try again.',
  mfa_required: 'Your role needs a second sign-in factor. Set one up with your organization first.',
  provider_unavailable: 'Aegis could not reach the identity provider. Try again shortly.',
  unavailable: 'Aegis could not open a session. Try again shortly.',
};

function useSignInError(): string | null {
  const [code] = useState(() => new URLSearchParams(window.location.search).get('signin_error'));
  // The message is read once. Take the code out of the address after that.
  useEffect(() => {
    if (code !== null)
      window.history.replaceState(window.history.state, '', window.location.pathname);
  }, [code]);
  if (code === null) return null;
  return lookup(providerErrors, code) ?? 'The identity provider could not sign you in. Try again.';
}

interface SignedOutProps {
  notice: SignedOutNotice;
  draftLost: boolean;
}

export function SignInScreen({ notice, draftLost }: SignedOutProps) {
  const api = useApi();
  const [info, setInfo] = useState<SessionInfo | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  const [attempt, setAttempt] = useState(0);
  const providerError = useSignInError();

  useEffect(() => {
    document.title = 'Sign in · Aegis';
    const controller = new AbortController();
    api.sessionInfo({ signal: controller.signal }).then(
      (value) => {
        setInfo(value);
      },
      (error: unknown) => {
        if (!controller.signal.aborted) setFailure(error);
      },
    );
    return () => {
      controller.abort();
    };
  }, [api, attempt]);

  return (
    <SignInFrame>
      <h1 tabIndex={-1}>Sign in to Aegis</h1>
      <SignedOut notice={notice} draftLost={draftLost} />
      {providerError ? (
        <Notice tone="bad" title="You are not signed in" role="alert">
          <p>{providerError}</p>
        </Notice>
      ) : null}
      {notice === 'signing-out' ? null : info ? (
        <Methods info={info} />
      ) : failure ? (
        <LoadError
          error={failure}
          onRetry={() => {
            setFailure(null);
            setAttempt(attempt + 1);
          }}
        />
      ) : (
        <Loading what="sign-in options" />
      )}
      {info?.demo ? <p className="sign-in-foot">Local demo, synthetic data</p> : null}
    </SignInFrame>
  );
}

function SignedOut({ notice, draftLost }: SignedOutProps) {
  const { signOut } = useSession();
  // Said here, because a provider sign-in loads the page again and forgets it.
  const draft = draftLost ? <p>An unpublished policy draft was cleared too.</p> : null;
  switch (notice) {
    case 'ended':
      return (
        <Notice tone="warn" title="Your session ended" role="status">
          <p>Everything that was on screen is cleared. Sign in to continue where you were.</p>
          {draft}
        </Notice>
      );
    // The other tab may still wait for the answer, or never get one.
    case 'signing-out-elsewhere':
      return (
        <Notice tone="warn" title="You asked to sign out in another tab" role="status">
          <p>
            Everything that was on screen is cleared. The other tab shows whether Aegis confirmed
            the sign-out.
          </p>
          {draft}
        </Notice>
      );
    case 'elsewhere':
      return (
        <Notice tone="warn" title="You signed out in another tab" role="status">
          <p>Everything that was on screen is cleared.</p>
          {draft}
        </Notice>
      );
    case 'signing-out':
      return (
        <Notice role="status">
          <p>Signing out. Keep this page open for a moment.</p>
        </Notice>
      );
    case 'signed-out':
      return (
        <Notice role="status">
          <p>You are signed out.</p>
        </Notice>
      );
    case 'sign-out-unconfirmed':
      return (
        <Notice tone="warn" title="Aegis did not confirm the sign-out" role="alert">
          <p>This page is cleared, but the session may still be open on the server.</p>
          <Button onClick={() => void signOut()}>Sign out again</Button>
        </Notice>
      );
    case null:
      return null;
  }
}

function Methods({ info }: { info: SessionInfo }) {
  const token = info.methods.includes('reader_token');
  const provider = info.methods.includes('oidc');
  if (!token && !provider) {
    return (
      <Notice tone="warn" title="No way to sign in is set up">
        <p>The person who runs Aegis must configure an identity provider.</p>
      </Notice>
    );
  }
  return (
    <div className="stack">
      {provider ? (
        <a
          className="button"
          data-tone="primary"
          href="/auth/login"
          onClick={() => {
            rememberReturnPath(window.location.pathname + window.location.search);
          }}
        >
          Sign in with your organization
        </a>
      ) : null}
      {provider && token ? <p className="or">or</p> : null}
      {token ? <TokenForm primary={!provider} /> : null}
    </div>
  );
}

function TokenForm({ primary }: { primary: boolean }) {
  const { signIn } = useSession();
  const [token, setToken] = useState('');
  const [missing, setMissing] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const wrong = reasonOf(failure) === 'unauthenticated';

  async function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    const value = token.trim();
    if (value === '') {
      flushSync(() => {
        setMissing(true);
      });
      focusFirstError(form);
      return;
    }
    setBusy(true);
    setFailure(null);
    try {
      await signIn(value);
    } catch (error) {
      flushSync(() => {
        setFailure(error);
        setBusy(false);
      });
      focusFirstError(form);
    }
  }

  return (
    <form className="stack" onSubmit={(event) => void submit(event)} noValidate>
      <InputField
        label="Reader token"
        hint={
          <>
            With it you can read everything and change nothing. The person who runs the Aegis server
            finds it in the file <Code>reader.token</Code>.
          </>
        }
        type="password"
        maxLength={256}
        disabled={busy}
        value={token}
        error={
          missing
            ? 'Enter the reader token.'
            : wrong
              ? 'Aegis does not accept this token. Check that you copied all of it.'
              : null
        }
        onChange={(event) => {
          setToken(event.target.value);
          setMissing(false);
        }}
      />
      {failure && !wrong ? <ActionError error={failure} /> : null}
      <Button type="submit" tone={primary ? 'primary' : 'plain'} busy={busy}>
        {busy ? 'Signing in' : 'Sign in with the token'}
      </Button>
    </form>
  );
}
