# Operator interface

> U1 fixed what the console says and does. The owner rejected how it looks, so U2 replaces the visual design. The content, words, states and focus rules below stay in force. The shapes and colors may change, but not what they distinguish.

The console answers three questions. **What needs me now?** The overview and the queue answer it. **What did the agent try to do, and did it happen?** The events and the page of a call answer it. **Is the evidence sound?** Health answers it. Prefer decisions and actual outcomes to totals. A number or a chart that leads to no action has no place here. The wireframes show the content that each page must have, not its exact layout. Their values are illustrative and IDs are shortened for display only.

## Navigation and access

The header shows the tenant, the signed-in identity with its roles, UTC time, the state of the connection and sign-out. On a small screen the identity and sign-out are in the menu. In demo mode it shows **Local demo · synthetic data**. Nothing in it tells a test installation from a real one. There is no tenant picker. **Connected** appears only while the last answer is at most 16 seconds old. After that the header always shows its age. **No connection** means that no usable answer arrived, and **Aegis has a fault** that Aegis itself reported an error. While connected, the age appears only on a wide screen.

| Page | Question | Who can open it | Start page of |
|---|---|---|---|
| Overview, `/overview` | What needs a person now, and where is it settled? | Operator, analyst | Operator, analyst |
| Events, `/events` | What did the agents try, and what happened? | Operator, analyst. A developer sees the events of their own agents | Developer |
| Calls by state, `/calls?state=…` | Which calls are in this state **now**? | As for events | |
| Call, `/calls/{id}` | Why was this allowed, denied or held, and what did the target report? | As for events. A reviewer sees only calls that have a review | |
| Reviews, `/approvals` and `/approvals/{id}` | Which exact change needs my decision, and how long do I have? | Reviewer, operator, analyst. Only a reviewer votes | Reviewer |
| Agents, `/agents` and `/agents/{id}` | Who owns this identity, what may it do, and how long does its credential last? | Operator, analyst. A developer sees their own | |
| Integrations, `/integrations` | Which destination and tools are bound, and do they match this release? | Operator, analyst, developer | |
| Policies, `/policies` and `/policies/{revision}` | Which rules decide, and what changed? | Operator, analyst. Only an operator publishes | |
| Health, `/health` | Is dispatch open and is the evidence current? | Operator, analyst | |

A person with several roles starts at the first of overview, events and reviews that one of the roles opens. So a reviewer who is also an analyst starts at the overview.

A hidden link is not access control. The management API makes every permission decision, and `GET /api/v1/me` lists the features of the installation. The role decides which of them a person can open.

**Open reviews.** Everyone who can open the queue sees the number of open reviews in the navigation and in the title of the page, for example `(4) Policies · Aegis`. If none is open, there is no number. A list that was cut at 100 reviews shows a plus. On a small screen it stands beside the menu button. A review whose time ran out leaves the number at once. If the number is not known, it says `?` and never 0. While the first answer is awaited, that takes two seconds. A new request is announced only to a reviewer.

**Background requests.** A request that a timer caused carries `Aegis-Background: 1` and does not count as use of the session. It counts only if a person moved the pointer, scrolled, clicked or typed since the last request that counted. A part of a page that opens by itself counts only within ten seconds after that. Loading a page, coming back to its window and the first page of the event list always count. So an unattended page reaches the idle limit. Every page asks once a minute whether the session still exists.

## Words and shapes for an outcome

The page of a call and the ended reviews use these words. The rows of a list have less room and say the same in fewer, such as **No answer yet** or **Effect unknown**. Color repeats the words and never stands alone. The lists use only the green, the red and the yellow of this table and draw the rest in ink or gray. The lists and the page of a call draw nothing at the target if nothing was sent, so the two rings for that appear only on the pages of the reviews.

| What is known | Words | Shape | Color |
|---|---|---|---|
| The target confirmed it | Succeeded | Filled disc with a check | Green |
| An operator recorded from a receipt that it happened | Happened, by receipt | Filled disc with a check | Green |
| An operator recorded from a receipt that nothing happened | Did not happen, by receipt | Ring with a slash | Ink, never green |
| Denied, rejected, expired, or ended before anything left Aegis | The decision or reason, and **Nothing sent** | Ring with a bar. The path ends before the border | Gray |
| It waits for a reviewer or for the agent | **Nothing sent yet** | Ring with two bars | Blue |
| Permission to send was used, without an answer yet | Dispatch reserved · completion unconfirmed | Half-filled ring | Blue |
| The target refused, or a call failed | Failed. Nothing changed. The reason follows | Filled square with a cross | Red |
| A read ended without an answer | Interrupted. A read changes nothing | Filled square with a cross | Red |
| No reliable answer | **Effect unknown · do not retry** | Broken ring with a question mark | Yellow |
| A state that this release does not know | Treated as unknown and named | As above | Yellow |

Green means that the target or a receipt confirmed the effect. An approval is not an effect. A yellow surface marks an unknown effect. Only two other things have one, and both mean that time or knowledge is running out: the last minute of a review, and a lost connection. A notice or a badge that asks for attention has a frame in dark yellow and no yellow surface. An event says what was true once, so a page that needs the present state asks for the call or for the list by state and never derives it from old events. If the first decision of a call lies outside the events that are loaded, its row says **Decided earlier**.

## 1. Overview

```text
3 things need a person
Most urgent first. Checked at 12:00:04 UTC, and again every 10 seconds.

23 min    Settle whether resolver-bot closed INC-1987               [Record the outcome]
without   Effect unknown · do not retry. The request may have …
an answer You can settle this
01:38     4 requests wait for a reviewer                            [See the queue]
2 h left  Replace the token of report-bot                           [Rotate credential]

Checked, and nothing to do
Dispatch   Open …      Evidence   No mismatch … up to sequence N …
```

The order is fixed: a ledger mismatch, a server that is not ready, closed dispatch, unknown effects, open reviews, credentials, an outdated verifier report, outdated integrations. An active agent is listed if none of its credentials works, or if the last of its tokens ends in less than four hours. An MCP client has no end and does not count for the second rule. A token lives for 24 hours at most. More than four agents, or more than four integrations, become one line that leads to their list. Of more than four unknown effects the three oldest keep a line each, and a fourth line leads to the others.

A new line appears at once, also above others, because a mismatch must not wait. A click on a line only opens a page.

Each line names one fact, who can act and the place where it is settled. There is no score. **Nothing needs a person** appears only if every source answered. If one failed, or is overdue while its last answer is old, the page says which check is missing and when it last worked. It then counts only the lines that a current answer confirms, and says of the others that they may be settled by now. Until the first agent has called, the page shows the steps to the first governed call and marks the finished ones.

## 2. Events

```text
Events                                              [Filter]  [Pause updates]
Agent: triage-bot  x   Decision: Deny  x                        12 calls, newest first

Seq   Last event, UTC   Agent        Asked to          Inside Aegis    ||  At the target
43    12:00:02          triage-bot   Close INC-1042    [DENY]--|       ||  Nothing sent
                                                                       ||  A rule forbids it
```

The rows come first. The filters open on request, and each active filter is a label that removes it. All of them are in the address. On a screen of 390 by 844 pixels at least five whole rows fit. The mark in each row shows how far the call got: it ends before the double line if nothing was sent.

Load the newest page of `GET /api/v1/events` without a cursor, use `before_seq` for older events and poll every two seconds from `next_after_seq`. Deduplicate by event ID. Group events by call ID. Keep events that belong to no call as rows of their own. One page examines a bounded number of events. If a filtered page is empty but has more, say so and offer to search further. New events move the rows only while the list is at its top. After someone scrolls into the list or pauses it, they wait behind a button that counts them. Only the events of a change that this person made still appear. On loss of connection freeze the last rows and show their age. Never replace a failed fetch with zero events.

## 3. Call

```text
resolver-bot tried to close INC-1987
Nobody can say yet whether it happened.

+-- Effect unknown · do not retry ---------------------------------------------+
|  Record the outcome                                                          |
|  Find the receipt of this call at Lab ticket service. Its key is the call ID |
|  ( ) It happened   ( ) Nothing happened   [Receipt reference]  [Record …]    |
+------------------------------------------------------------------------------+

Inside Aegis                                            ||  At the target
Request ---- Decision ---- Review ---- Dispatch - - - - ||  Effect unknown

Evidence   [Show safe event fields]                       Recorded facts
```

The heading says who tried what. The first line says whether it happened. The next step for this person comes before everything else: the form for an operator, **Needs an operator** for an analyst, the link to the review for a reviewer. The path from the request to the outcome keeps the border between Aegis and the target.

An operator records what the receipt shows. A dialog repeats the call, the resource, the choice and the receipt and says that it cannot be changed later. Without a receipt the call stays open. If someone else was first, or the answer was lost, the page says whose record is stored and what became of the own one, also if that record arrives later. Never offer to send again.

Keep the recorded verdict separate from any later preview. A `call.permitted` event proves authorization only. Evidence badges distinguish **No checkpoint**, **Verified through sequence N**, **Newer events unverified**, **Verification unavailable** and **Mismatch**. Show verified only if a report of the independent verifier covers the event. **Mismatch** also appears if a stored event has no valid signature or the call differs from its events. Do not render raw prompts, markup, credentials or untrusted trace data.

## 4. Reviews

```text
Reviews                                                              4 open
Requests that wait for a person. The one that expires first is on top.

resolver-bot asks to close INC-2048
REVIEW REQUIRED   No action sent   Expires 12:05:00 UTC
+ Change: Close INC-2048 | Target: Lab ticket service | Time left: 04:12 +   stays in view
What you are deciding                         Your decision
Requester, owner, operation, destination,     ( ) Reject request
incident, version, change, policy             ( ) Approve this exact change
[Show safe evidence]                          Reason […]        [Continue]
```

The queue has no bulk action and no selection. A row holds its place until ten seconds after someone last moved the pointer over the list, touched it or used the keyboard in it. After that a new request can move the rows, also under a resting pointer. A click on a row only opens the review. New requests wait behind a button, and a review that ended reads **No longer open**.

While someone decides, the change, the target and the time left stay in view. On a phone held sideways they share one line. Only on a screen that is both lower than 26rem and narrower than 40rem, such as a small phone held sideways or a page at 400% zoom, they scroll away, because they would cover the form. Nothing is preselected. The person chooses a decision, then a reason that fits it, then confirms in a dialog that repeats destination, resource and change. Fetch the review again before showing the dialog. Submit one conditional vote. If the answer is lost, ask for the state before offering anything. On 409, 410 or 412 show what changed. If someone else decides or the time runs out while the dialog is open, say so there and disable it.

After an approval show **Approved · waiting for agent** and until when it can be used. After its use show what happened to the call. Never show an approval as completed. A person who cannot decide reads why. After a decision a reviewer gets a link to the next open review. A link opens the ticket at its source if the installation configures one. Aegis never shows ticket text.

## 5. Agents, integrations, policies and health

- **Agents.** Each tool in words, the decision, and why. A credential shows when it ends, with **Ends soon** in the last four hours. After a registration or a rotation the dialog shows the token once, together with an example request that holds a variable in place of the token. Never log or store the token. If the answer to a change was lost, the page reads the agent again and says whether the change is there.
- **Integrations.** The approved label, the revision, the tools in words and whether they match this release. Show that a secret is set, never the secret, an internal address or a free destination field.
- **Policies.** Rules stand together by agent. From eleven rules on they can be searched. A sentence counts them by decision. A comparison counts more than ten changes before it lists them, with new rights first. Publishing needs the current ETag. A revert creates a new revision. The editor has the new look only, because a later milestone may replace its rule form. The comparison looks at decisions only. A changed reason code does not appear in it, and the page says so.
- **Health.** Dispatch, evidence and timings. Unknown calls link to their list. Keep unreachable, stale and verified apart.

## States

Every page has a designed answer for each of these. None of them looks like another. A page asks again every two to five seconds while its content is in motion: events, open calls and reviews, and health. The overview, agents, integrations, policies and a call that has ended ask every ten, because someone else or the verifier can still change what they show. Three pages do not ask again: a review whose call has ended, a list of ended calls, which says when it was loaded, and the policy editor, which must not lose a draft.

| State | What the page does |
|---|---|
| Loading | Names what it loads. Empty lines appear after 0.4 seconds |
| Empty | Says what will appear here and what brings it about |
| Partial | Says which part is missing. It never counts a missing part as zero |
| Failed | Says what happened, gives the request ID and offers to try again. The ID is not read out, because every answer brings another one |
| Stale | Keeps the last values, says which list or page is not current, why, and how old it is. Also when Aegis takes long to answer |
| No connection | The header says it, and the number of open reviews becomes `?`. The events say **Connection lost**, or **Updates stopped** if Aegis itself refused or failed |
| No access | Says that this role cannot open the page and leads to one that it can |
| Session ended | Clears all evidence in every open tab |

## Interaction checks

- Keyboard navigation reaches every filter, row and dialog. Restore focus on return. Announce changes without moving focus or reading every poll. If the part that has the focus goes away, move the focus to what took its place or to the nearest heading around it. In a list, stay with the row even if it moves. Lead a refused form to its first error, and give the focus back to the control that was pressed.
- On narrow screens show time, action, decision and outcome first. Never hide the target or the expiry in a tooltip.
- Avoid nested grids for simple stacks. WebKit lays out each level again, and six levels froze the page of a review. `pnpm run test:browsers` covers Firefox and WebKit.
- Clear cached evidence on sign-out or session expiry, in every open tab. Avoid sensitive URL parameters, third-party analytics and external fonts. The only browser storage is the page to return to after a sign-in at the provider.
- Keep an unpublished policy draft in memory for the session and say that it exists. Render every value from an agent or a target as plain text, show invisible characters as codes, and disallow framing.
- Verify that a person can trace a disputed action from event to revision, review and outcome within two minutes without database access. Record uncertainty explicitly when the effect is unknown.

**Checked on 24 December 2026.** 400 browser tests run in Chromium against a mock server, and 286 unit tests cover the logic. axe found no WCAG 2.2 A or AA violation on any page or state of the tests in both themes, and no page scrolled sideways from 320 to 1920 pixels.

**Not checked on this version.** The complete tests in Firefox and WebKit, every page against the real server, a real screen reader, and the two-minute task with a person who does not know the system. U2 repeats the first two after it replaces the design.
