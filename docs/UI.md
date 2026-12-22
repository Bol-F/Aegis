# Operator interface

The first screen answers **what did the agent try to do, and did it happen?** Open the investigation feed after sign-in. Prioritize decisions and actual outcomes over aggregate charts. All values in the wireframes are illustrative. IDs are shortened for display only.

## Navigation and access

Use a persistent tenant label and environment badge. The header shows the signed-in identity, active role, UTC time, connection age and sign-out. In demo mode show **Local demo · synthetic data**. There is no tenant picker.

- **Investigate → Events** (`/events`, P1). Which actions need attention? Analysts and operators follow the tenant feed. Developers see owned agents only from P2. The first release uses a local read-only analyst.
- **Investigate → Call** (`/calls/{id}`, P1). Why was this allowed, denied or held, and what did the target report? Deep links preserve filters and scroll position. A reviewer sees just the call related to an eligible review.
- **Review → Pending** (`/approvals` and `/approvals/{id}`, P3). What exact operation needs my decision before expiry? Reviewers get an oldest-first queue with time remaining. No bulk action.
- **Configure → Agents** (`/agents` and `/agents/{id}`, P2). Who owns this identity, how does it authenticate, what may it do and when was it last used? Link to its filtered calls. Only operators can issue, rotate or disable credentials. Show a new value once, outside analytics and logs.
- **Configure → Integrations** (`/integrations`, P2). Which destination, connector revision and tools are bound? Show the approved display label and health. Display secret reference status, never the secret, internal network details or a free-form destination editor. P4 adds the read-only MCP connection instructions.
- **Configure → Policies** (`/policies` and `/policies/{revision}`, P2). Which rules changed each agent's rights? Compare immutable revisions, preview on synthetic examples, show added grants first and require a fresh active ETag to publish. A revert creates a new revision. Analysts have read-only history.
- **Operations → Health** (`/health`, P2). Is evidence current? Show readiness, audit head age, unknown calls and gateway timings. Add checkpoint freshness in P3, and export lag in P5. Keep unreachable, stale and verified states separate.

Render only available routes for the current phase and role. A hidden button is not access control. The management API makes every permission decision. P1 implements only sign-in, the feed and one call detail route.

## 1. Events

```text
Aegis   lab   Local demo · synthetic data           demo-analyst   Sign out
Investigate / Events                                Last update 12:00:04 UTC

[Search call ID]  [Agent  All]  [Tool  All]  [Decision  All]  [Last hour]
[Pause updates]   [Reset filters]                           1 matching call

Time UTC   Agent        Tool             Decision   Outcome    Call ID
12:00:02   triage-bot   incident.close   DENY       Denied     8a2c…cc63  >

[Older events]                                         Newest first
```

Load the newest page of `GET /api/v1/events` without a cursor, use `before_seq` for older events and poll every two seconds from the returned `next_after_seq`. Deduplicate by event ID. Group related events by call ID for this view, showing the highest sequence and linking to the full timeline. Preserve non-call administrative events as separate rows. On paginated history, indicate when a shown state is historical. Display a new-events count when the user has paused or scrolled.

Empty state offers the demo instructions if authorized. On loss of connection freeze the last known rows and show their age. Never replace a failed fetch with zero events. Search by full ID. Use textual badges for decisions and outcomes, with an icon or color as secondary emphasis.

## 2. Call detail

```text
< Back to filtered events                       [Copy full call ID]
Call 8a2c…cc63                                  12:00:02 UTC
DENY   close_forbidden                          No dispatch reserved

Identity       triage-bot                Owner       demo owner
Action         incident.close            Target      lab-tickets · revision 1
Resource       INC-1042                  Version     7
Resolution     resolved                  Policy      p1 / block-close

Evidence
Seq 42   12:00:02.143   call.denied       Agent was not allowed to close
Dispatches     0                         Target receipt    None
Verification   No independent checkpoint for this range

[Show safe event fields]                  [View policy revision]
```

Load `GET /api/v1/calls/{id}`. Link to the immutable policy record from P2. Keep the recorded verdict separate from any later preview. A `call.permitted` event proves authorization only. For `dispatching` say **Dispatch reserved · completion unconfirmed**. For `unknown` put **Effect unknown · do not retry** above the timeline. Show receipt-based reconciliation only to an operator and never offer a resend action.

Evidence badges distinguish **No checkpoint**, **Verified through sequence N**, **Newer events unverified**, **Verification unavailable** and **Mismatch**. Show verified status only if a trusted verifier report covers the event. P1 does not claim verification from a successful database query. Do not render raw prompts, markup, credentials or untrusted trace baggage.

## 3. Approval detail

```text
Review / Pending / a34f…e803                   Expires 12:05:00 UTC · 02:12
REVIEW REQUIRED                                No action sent

Requester       resolver-bot                   Owner          ticket-team
Operation       Close one incident             Destination    lab-tickets · r1
Incident        INC-1042                       Match version  7
Change          Status to closed               Resolution     resolved
Policy          p3 / review-close              Valid for      This call once

[View safe evidence]                           [Select review reason]
[Reject request]                               [Approve this exact change]

Approval permits one resubmission by the original agent before expiry.
```

Fetch the review and ETag immediately before showing the confirmation. Display server-derived facts from the normalized action. Bind focus to a confirmation dialog that repeats destination, resource and change. No preselected approval, default Enter action or agent-authored rationale. Require a reason for either vote.

Submit a single conditional vote. Disable controls while in flight. If the response is lost, refresh status before offering another action. On 409, 410 or 412 show the observed state, who decided if authorized, and what changed. Stop the countdown at expiry and recheck on the server. After approval show **Approved · waiting for agent**. After consumption show the actual call status. Never display **Completed** based solely on a vote.

## Interaction checks

- Keyboard navigation reaches every filter, row and dialog. Restore focus on return. Announce status changes without moving focus or reading every poll.
- On narrow screens show time, action, decision and outcome first. Keep all review facts and both choices visible before confirmation. Never hide the target or expiry in a tooltip.
- Clear cached evidence on sign-out or session expiry. Avoid sensitive URL parameters, browser storage, third-party analytics and external fonts. Render fields as text and disallow framing.
- Verify that a person can trace a disputed action from event to revision, review and outcome within two minutes without database access. Record uncertainty explicitly when the effect is unknown.
