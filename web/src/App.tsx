import { useEffect } from 'react';
import type { Me } from './api/types.ts';
import { Announcer } from './components/Announcer.tsx';
import { ErrorBoundary } from './components/ErrorBoundary.tsx';
import { LoadError, Loading, Notice } from './components/Notice.tsx';
import { Page } from './components/Page.tsx';
import { Link, navigate, useLocation, usePagePosition } from './router.tsx';
import { canOpen, homePath, matchRoute, pageOf, sectionOf, type Route } from './routes.ts';
import { AgentScreen } from './screens/agents/AgentScreen.tsx';
import { AgentsScreen } from './screens/agents/AgentsScreen.tsx';
import { ApprovalScreen } from './screens/approvals/ApprovalScreen.tsx';
import { ApprovalsScreen } from './screens/approvals/ApprovalsScreen.tsx';
import { CallScreen } from './screens/calls/CallScreen.tsx';
import { CallsScreen } from './screens/calls/CallsScreen.tsx';
import { EventsScreen } from './screens/events/EventsScreen.tsx';
import { HealthScreen } from './screens/health/HealthScreen.tsx';
import { IntegrationsScreen } from './screens/integrations/IntegrationsScreen.tsx';
import { OverviewScreen } from './screens/overview/OverviewScreen.tsx';
import { LostDraftNotice } from './screens/policies/DraftNotice.tsx';
import { useDraftGuard } from './screens/policies/drafts.ts';
import { PoliciesScreen } from './screens/policies/PoliciesScreen.tsx';
import { PolicyScreen } from './screens/policies/PolicyScreen.tsx';
import { SignInScreen } from './screens/signin/SignInScreen.tsx';
import { useSession } from './session.tsx';
import { ReviewWatch } from './ReviewWatch.tsx';
import { Shell } from './Shell.tsx';

export function App() {
  const { state, retry } = useSession();
  switch (state.phase) {
    case 'starting':
      return (
        <main className="sign-in" id="main">
          <Loading what="Aegis" />
        </main>
      );
    case 'unreachable':
      return (
        <main className="sign-in" id="main">
          <div className="sign-in-panel">
            <h1>Aegis</h1>
            <LoadError error={state.error} onRetry={retry} />
          </div>
        </main>
      );
    case 'signed-out':
      return <SignInScreen notice={state.notice} draftLost={state.draftLost} />;
    case 'signed-in':
      // A new key for each session throws away every piece of component state.
      return (
        <Announcer key={state.id}>
          <ReviewWatch>
            <SignedIn me={state.me} draftLost={state.draftLost} />
          </ReviewWatch>
        </Announcer>
      );
  }
}

function SignedIn({ me, draftLost }: { me: Me; draftLost: boolean }) {
  const location = useLocation();
  const route = matchRoute(location.path);
  const home = homePath(me);
  const atRoot = location.path === '/';

  usePagePosition(location, pageOf(location.path, location.search));
  useDraftGuard();
  useEffect(() => {
    if (atRoot && home !== null) navigate(home, { replace: true });
  }, [atRoot, home]);

  if (atRoot && home !== null) return null;
  const allowed = route !== null && canOpen(route.name, me);
  return (
    <Shell me={me} current={allowed ? sectionOf(route.name) : null}>
      {draftLost ? <LostDraftNotice /> : null}
      <ErrorBoundary key={location.path}>
        {allowed ? <Screen route={route} /> : <Unavailable known={route !== null} home={home} />}
      </ErrorBoundary>
    </Shell>
  );
}

function Screen({ route }: { route: Route }) {
  switch (route.name) {
    case 'overview':
      return <OverviewScreen />;
    case 'events':
      return <EventsScreen />;
    case 'calls':
      return <CallsScreen />;
    case 'call':
      return <CallScreen key={route.id} id={route.id} />;
    case 'approvals':
      return <ApprovalsScreen />;
    case 'approval':
      return <ApprovalScreen key={route.id} id={route.id} />;
    case 'agents':
      return <AgentsScreen />;
    case 'agent':
      return <AgentScreen key={route.id} id={route.id} />;
    case 'integrations':
      return <IntegrationsScreen />;
    case 'policies':
      return <PoliciesScreen />;
    case 'policy':
      return <PolicyScreen key={route.revision} revision={route.revision} />;
    case 'health':
      return <HealthScreen />;
  }
}

function Unavailable({ known, home }: { known: boolean; home: string | null }) {
  return (
    <Page
      documentTitle="Not available"
      heading={known ? 'This page is not available to you' : 'There is no page here'}
    >
      <Notice>
        <p>
          {known
            ? 'Your role or this installation does not include it. Ask an operator if you need it.'
            : 'Check the address.'}
        </p>
        {home === null ? (
          <p>Your account has no role yet, so there is nothing else to open.</p>
        ) : (
          <p>
            <Link to={home}>Go to your first page</Link>
          </p>
        )}
      </Notice>
    </Page>
  );
}
