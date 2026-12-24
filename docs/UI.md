# Operator interface

> U1 fixed what the console says and does, and U2 replaced how it looks. [Design system](#design-system) describes the look. The [report on U2](reports/U2.md) has pictures and a script for a first visit.

The console answers three questions. **What needs me now?** The overview and the queue answer it. **What did the agent try to do, and did it happen?** The events and the page of a call answer it. **Is the evidence sound?** Health answers it. Prefer decisions and actual outcomes to totals. A number or a chart that leads to no action has no place here. The wireframes show the content that each page must have, not its exact layout. Their values are illustrative and IDs are shortened for display only.

## Navigation and access

The navigation stands beside the page and holds **Go to**, the pages, the signed-in identity with its roles and sign-out. On a small screen the first three pages and **Go to** are tabs at the bottom, and the menu beside them holds everything. The top of the page shows the state of the connection, UTC time and the tenant. In demo mode it shows **Local demo, synthetic data**. Nothing in it tells a test installation from a real one. There is no tenant picker. **Connected** appears only while the last answer is at most 16 seconds old. After that its age replaces it. **No connection** means that no usable answer arrived, and **Aegis has a fault** that Aegis itself reported an error.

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

**Go to.** `Ctrl K`, on a Mac `Cmd K`, or the button opens a field that leads to a page, an agent or a call. It offers only pages that this person can open. An agent is found by a part of its name in `GET /api/v1/agents`, which is asked only while the field is open. A call opens by its whole ID, because no endpoint looks for a part of one, and the field says so. Nothing is chosen until someone types or uses the arrows, so Enter does nothing right after it opens. A choice belongs to the place and not to its position, so a name that arrives late does not move it. The field says that a name is missing only after a current answer. It closes with `Esc`, with its button, with a press beside it and when the page changes. It never opens above another dialog, and it stores nothing.

**Open reviews.** Everyone who can open the queue sees the number of open reviews in the navigation and in the title of the page, for example `(4) Policies · Aegis`. If none is open, there is no number. A list that was cut at 100 reviews shows a plus. On a small screen it stands on the tab. A review whose time ran out leaves the number at once. If the number is not known, it says `?` and never 0. While the first answer is awaited, that takes two seconds. A new request is announced only to a reviewer.

**Unknown effects.** Everyone who can open calls sees the number of unknown effects beside Events, in amber, on every page. It follows the same rules: `?` if it is not known, and never 0. A new one is announced on every page as **A call has an unknown effect. Do not retry it.** The number, the line above the events and the overview share one answer, so they never contradict each other. When the open call is settled, they ask again at once.

**Background requests.** A request that a timer caused carries `Aegis-Background: 1` and does not count as use of the session. It counts only if a person moved the pointer, scrolled, clicked or typed since the last request that counted. A part of a page that opens by itself counts only within ten seconds after that. Loading a page, coming back to its window and the first page of the event list always count. So an unattended page reaches the idle limit. Every page asks once a minute whether the session still exists.

## Design system

**The crossing.** Every page has two sides, inside Aegis and at the target, and shows what crossed between them. The wall between the sides is the one bold element. Everything around it stays quiet.

The files are in `web/src/styles`. `tokens.css` holds every color, type size, weight, distance and radius. `components.css` holds the parts, `shell.css` the frame and `sides.css` the pages with two sides that are no list of calls. The other files belong to single pages. A test fails if any file but the first has a color, a type size or a radius of its own.

| Role | Token | Meaning |
|---|---|---|
| Outside | `--outside` | The ground of the page and the side of the target |
| Inside | `--inside`, `--inside-strong` | The side of Aegis, forms, what is selected |
| Wall | `--wall`, `--nav`, `--action`, `--link` | Ultramarine: the wall, the navigation, the main action, links |
| Confirmed | `--done` | Only for an effect that the target or a receipt confirmed. A test checks each use |
| Refused, failed, dangerous | `--failed`, `--failed-soft` | A denial, a failure, a lost connection, an action that stops something |
| Unknown | `--unknown-fill`, `--unknown-soft` | Only for an unknown effect |

- **Type.** Mona Sans for text and Geist Mono for IDs, codes and times. Sizes are 12.5, 13, 14, 15, 16, 19 and 22 pixels. The answer above a call has 28 pixels, on a phone 24. Two smaller sizes serve only the words below an icon in the navigation. Weights are 440, 560, 640 and 680. Digits have equal widths.
- **Space.** Steps of 4, 8, 12, 16, 20, 28 and 36 pixels. A row is 42 pixels high, a control 38, and on a phone 44.
- **Corners.** 6 pixels for a small part, 9 for a control, 14 for a box, 16 for the call beside its list and for a dialog, and round for a tag.
- **Surfaces.** A page lies flat. Only what lies above it has a shadow: the call beside its list, the decision of a review, a dialog, the menu of a phone. In the dark theme these are lighter than the page, because a shadow says little there.
- **The wall has one place.** The side of the target is as wide on every page of rules, reviews and health, so the wall does not jump from page to page. Lists of calls need more room for the outcome and have their own width.
- **Page head.** The title, one line below it that says what the page is for or what is true now, and the actions in a second row at the right edge.
- **Icons.** Phosphor, as lines in one color. The page that is open has the filled one. The shapes for an outcome are drawn for Aegis and belong to no set.
- **Buttons.** One main action in blue. A plain button has a frame, a quiet one has none. The main action of a form is pale blue until the form is complete, and still says what is missing when someone presses it. A button that leads to something dangerous has a red frame, and the one that does it is solid red. Each has the states hover, focus, pressed, disabled and busy.
- **Motion.** The call slides in within 160 milliseconds, and a change of color takes 120. Nothing moves for someone who asked for less motion.
- **Themes.** Light and dark have their own values for each role. The system decides which one is shown.

**Rules are gates.** A rule is no call, so its line looks different. A thin arrow in ink goes through a gap in the wall if a rule lets calls pass, two bars hold it before the wall if a person must review, and one bar ends it if Aegis denies. It is never green, because nothing happened yet. The line of a call is solid up to the wall and dashed only behind it, where nobody knows what became of the call. A test checks that on every page. Agents, integrations and policies use it, and health draws the present state of dispatch with it. If the page does not know a decision, it draws a closed wall. The wall is closed too for an agent without a working credential, for a tool or an integration that is switched off, and for a rule that a stricter one overrules. The table names that stricter rule. On health the wall is open only while the last answer is current, Aegis is ready and dispatch is open.

The list of calls has four layouts, and its own width decides, not the width of the window: with the sequence number, without it, two lines for each row, and three lines on a phone. On a phone the lists of agents, rules and reviews have no wall. Each row is a block of lines that names its target in words, because a strip for one name took a third of the screen. A row that opens something ends with a small arrow where the list is wide. The call has two: the path runs from left to right on a page and from top to bottom in a panel or on a phone.

## Words and shapes for an outcome

The page of a call and the ended reviews use these words. The rows of a list have less room and say the same in fewer, such as **No answer yet** or **Effect unknown**. Color repeats the words and never stands alone. The lists and the page of a call draw nothing at the target if nothing was sent, so the two rings for that appear only on the pages of the reviews.

| What is known | Words | Shape | Color |
|---|---|---|---|
| The target confirmed it | Succeeded | Filled disc with a check | Green |
| An operator recorded from a receipt that it happened | Happened, by receipt | Filled disc with a check | Green |
| An operator recorded from a receipt that nothing happened | Did not happen, by receipt | Ring with a slash | Ink, never green |
| Denied, rejected, expired, or ended before anything left Aegis | The decision or reason, and **Nothing sent** | Ring with a bar. The path ends at a bar before the wall | Ink |
| It waits for a reviewer or for the agent | **Nothing sent yet** | Ring with two bars. The path is held at two bars before the wall | Ink |
| Permission to send was used, without an answer yet | Dispatch reserved, completion unconfirmed | Half-filled ring. The path is dashed behind the wall | Ink |
| The target refused, or a call failed | Failed. Nothing changed. The reason follows | Filled square with a cross | Red |
| A read ended without an answer | Interrupted. A read changes nothing | Filled square with a cross | Red |
| No reliable answer | **Effect unknown. Do not retry.** | Amber sign with a question mark. The path is dashed behind the wall | Amber |
| A state that this release does not know | Treated as unknown and named | As above | Amber |

Green means that the target or a receipt confirmed the effect. An approval is not an effect. Amber marks an unknown effect and nothing else on the pages with the new design. A decision is a tag with a frame and a line icon. Only the icon of a denial and the bar at the end of its path are red, because a denial is the normal work of Aegis and not a fault. An outcome has a solid shape and never a frame, so nobody takes an approval for an effect. An event says what was true once, so a page that needs the present state asks for the call or for the list by state and never derives it from old events. If the first decision of a call lies outside the events that are loaded, its row says **Decided earlier**.

## 1. Overview

```text
3 things need a person
Most urgent first. Checked at 12:00:04 UTC, and again every 10 seconds.

+-- <?> Did resolver-bot close INC-1987?   23 min --+  +-- 4 requests wait …   1 min 38 s --+
|  Effect unknown. Do not retry. The request may …  |  |  Close INC-2051  resolver-bot  1:38 |
|  (agent)--------------------||- - - - - <?>       |  |  …                                  |
|  You can settle this      [Record the outcome]    |  |  Needs a reviewer.  [See the queue] |
+---------------------------------------------------+  +-------------------------------------+
Replace the token of report-bot          2 h left                          [Rotate credential]

Dispatch   Open …      Evidence   No mismatch … up to sequence N …

Latest calls                                                                      All events >
```

The order is fixed: a ledger mismatch, a server that is not ready, closed dispatch, unknown effects, open reviews, credentials, an outdated verifier report, outdated integrations. An active agent is listed if none of its credentials works, or if the last of its tokens ends in less than four hours. An MCP client has no end and does not count for the second rule. A token lives for 24 hours at most. More than four agents, or more than four integrations, become one line that leads to their list. Of more than four unknown effects the three oldest keep a line each, and a fourth line leads to the others.

A new line appears at once, also above others, because a mismatch must not wait. A click on a line only opens a page.

Each line names one fact, who can act and the place where it is settled. There is no score. What was checked and needs nobody stands below in one line, and it names an integration that is switched off. The latest calls follow as the rows of the events. **Nothing needs a person** appears only if every source answered. If one failed, or is overdue while its last answer is old, the page says which check is missing and when it last worked. It then counts only the lines that a current answer confirms, and says of the others that they may be settled by now. Until the first agent has called, the page shows the steps to the first governed call and marks the finished ones.

## 2. Events

```text
Events   12 calls so far. Newest first.                                  Connected 12:00:04 UTC
[All events]  Effect unknown 1  Waiting for a reviewer 4  Denied        [Filter] [Pause updates]
<?> Effect unknown. Did resolver-bot close INC-1987? Do not retry.              [Open the call]
                                                     wall
Time, UTC   Agent         Asked to         Inside Aegis  ||  At the target              Call ID
12:00:02    triage-bot    Close INC-1042   (Denied)---|  ||  Nothing sent              0dc1…76c9
11:59:58    triage-bot    Read INC-1042    (Allowed)----------- (v) Succeeded          3954…d6aa
11:46:10    resolver-bot  Close INC-1987   (Approved)- - - - -  <?> Effect unknown     2e72…c79a
```

The rows come first. Four links above them answer the questions people ask most, and the number of unknown effects stands in the second. A call with an unknown effect also stays on top of the list, however old it is, and on a large screen it stays in view while someone scrolls. Its button only opens the call. The one blue button that records an outcome is in the form. If nobody could check for one, the line says **Unknown effects are not checked**. The filters open on request, and each active filter is a label that removes it. All of them are in the address. A filter narrows the marked list and does not take the mark away. On a screen of 390 by 844 pixels at least five whole rows fit. The line in each row shows how far the call got. The names of the two sides stand above the rows, also on a phone. The wall opens only where something went through. The reason for a denial stands inside, beside the decision, because Aegis gave it. The list by state looks the same and is one of the four links. A choice named **Other states** leads from it to the states that have no link. While updates are paused, a label beside the title says so and counts what waits. If the feed fails meanwhile, the label says that newer events are not checked.

From a width of 1000 pixels a call opens beside its list, so that calls can be compared. The list keeps its filters and its updates, and the row that was pressed stays under the pointer when its call opens and closes. The arrows lead to the next call, Escape or the cross closes it, and another button gives it the whole page. Each call starts at its title. Escape never closes a form that someone fills in, and a filter that closes the call keeps the keyboard. A list belongs to the person who opened it. When someone else signs in, the call opens without it, also after the page was loaded again. If the window gets too narrow for both, the call stays and keeps the keyboard. On a smaller screen the call is a page of its own.

Load the newest page of `GET /api/v1/events` without a cursor, use `before_seq` for older events and poll every two seconds from `next_after_seq`. Deduplicate by event ID. Group events by call ID. Keep events that belong to no call as rows of their own. One page examines a bounded number of events. If a filtered page is empty but has more, say so and offer to search further. New events move the rows only while the list is at its top. After someone scrolls into the list or pauses it, they wait behind a button that counts them. Only the events of a change that this person made still appear. On loss of connection freeze the last rows and show their age. Never replace a failed fetch with zero events.

## 3. Call

```text
<?> Effect unknown. Do not retry.
resolver-bot tried to close INC-1987
Nobody can say yet whether it happened. The request may have reached the target, …

+-- Record the outcome --------------------------------------------------------+
|  Sending this again could repeat the change.                                 |
|  1 Copy this call ID.                  3 What does the receipt show?         |
|  2 Look it up at Lab ticket service.     ( ) It happened ( ) Nothing happened |
|    No receipt? Ask, and leave this open. [Receipt reference]  [Record …]     |
+------------------------------------------------------------------------------+

Inside Aegis                                            ||  At the target
Request ---- Decision ---- Review ---- Dispatch --------- - <?> Effect unknown

Signed evidence   [Show safe event fields]                Recorded facts
```

The heading gives the outcome in the words of the lists, and then who tried what. The sentence below it says whether it happened. If Aegis or a reviewer ended the call, or a review is open, the sign beside the heading is the one of that decision in the lists. The next step for this person comes before everything else: the form for an operator, **Needs an operator** for an analyst, the link to the review for a reviewer. The path from the request to the outcome keeps the border between Aegis and the target.

An operator records what the receipt shows. The form leads there in three steps, says how long the call has had no answer, and what to do without a receipt. It says that nobody can change a record later. A dialog repeats the call, the resource, the choice and the receipt and says it again. Without a receipt the call stays open. If someone else was first, or the answer was lost, the page says whose record is stored and what became of the own one, also if that record arrives later. Never offer to send again.

Keep the recorded verdict separate from any later preview. A `call.permitted` event proves authorization only. Evidence badges distinguish **No checkpoint**, **Verified through sequence N**, **Newer events unverified**, **Verification unavailable** and **Mismatch**. On a call, what is missing comes first: **Not verified yet** if the verifier has reached none of its events, and never a badge that starts with verified. Show verified only if a report of the independent verifier covers the event. **Mismatch** also appears if a stored event has no valid signature or the call differs from its events. Do not render raw prompts, markup, credentials or untrusted trace data.

## 4. Reviews

```text
Reviews                                                              4 open
Requests that wait for a person. The one that expires first is on top.

01:35  Close INC-2051  resolver-bot   ticket-team   12:02:15   [Review]---|| ||  Lab ticket service
04:20  Close INC-2048  resolver-bot   ticket-team   12:05:00   [Review]---|| ||  Lab ticket service

resolver-bot asks to close INC-2048
(agent)----------------------------------------------------------|| ||  - - - (target)
resolver-bot    (Review required)  No action sent  Expires 12:05:00 ||  Lab ticket service
What you are deciding                  04:12 left to decide         ||  Nothing sent yet
Change       Status to closed          Close INC-2048               ||  If you approve
Incident, version, destination,        ( ) Reject request           ||    The agent may make …
operation, requester, owner, policy    ( ) Approve this exact change||  If you reject, or time …
[Show safe evidence]                   Reason […]    [Continue]     ||    Nothing is sent. …
```

The queue has no bulk action and no selection. Each row has a button that only opens the review. It says **Review** if this person can decide, and **Open** if not, with the reason below the request. The first one that this person can decide has the main color. Below two minutes the time left is marked. If an approval led to an unknown effect, a line between the queue and the ended reviews says so until an operator settles it. What waits for a decision comes first, because it runs out. A row holds its place until ten seconds after someone last moved the pointer over the list, touched it or used the keyboard in it. After that a new request can move the rows, also under a resting pointer. A click on a row only opens the review. New requests wait behind a button, and a review that ended reads **No longer open**. Its row has no line, because the list below says how it ended. That stays so when it was the last open request.

On a screen of 1024 by 768 pixels or more, everything that a decision needs fits without scrolling. On a phone a bar at the bottom keeps the change, the time left and **Decide** within reach of a thumb, so that the request is read first. **Decide** opens the choices in the same place and puts the focus on the first of them, and what was chosen stays when the bar is closed again. Nothing in it moves when someone chooses. While someone decides, the change, the target and the time left stay in view. On a phone held sideways they share one line. Only on a screen that is both lower than 26rem and narrower than 40rem, such as a small phone held sideways or a page at 400% zoom, they scroll away, because they would cover the form. Nothing is preselected, and **Continue** gets the main color only when a decision and a reason are there. The person chooses a decision, then a reason that fits it, then confirms in a dialog that repeats destination, resource and change. Fetch the review again before showing the dialog. Submit one conditional vote. If the answer is lost, ask for the state before offering anything. On 409, 410 or 412 show what changed. If someone else decides or the time runs out while the dialog is open, say so there and disable it.

After an approval show **Approved, waiting for agent** and until when it can be used. After its use show what happened to the call. Never show an approval as completed. The side of the target follows what is known: after the deadline it no longer says what an approval would do, and while the answer to a vote is lost it says **Not known now**. A person who cannot decide reads why. After a decision a reviewer gets a link to the next open review. A link opens the ticket at its source if the installation configures one. Aegis never shows ticket text.

## 5. Agents, integrations, policies and health

- **Agents.** The list shows for each agent its owner, its credential, its last call, how many tools it may use, may use after a review or is denied, and the integration behind them. If a call of the agent has an unknown effect, its row and its page say so. A date from another time of the year has its year. The page of one agent has each tool in words, the decision, and why. **Disable agent** is the only red button there. A credential shows when it ends, with **Ends soon** in the last four hours. After a registration or a rotation the dialog shows the token once, together with an example request that holds a variable in place of the token. Never log or store the token. If the answer to a change was lost, the page reads the agent again and says whether the change is there.
- **Integrations.** The approved label, the revision, the tools in words and whether they match this release. Show that a secret is set, never the secret, an internal address or a free destination field.
- **Policies.** The page starts with the rules that decide now, read from the active revision, and lists the revisions below. Rules stand together by agent. From eleven rules on they can be searched. The first eight are shown there, with a link to all of them. A sentence counts them by decision. The page of a revision starts with what it changed, because that is the question of the person who checks it, and its rules follow. A line counts the changes and how many of them grant more than before, and those come first. More than ten changes are listed only on request. Publishing needs the current ETag. A revert creates a new revision. The editor has the new look only, because a later milestone may replace its rule form. The comparison looks at decisions only. A changed reason code does not appear in it, and the page says so.
- **Health.** Dispatch, evidence, timings and the requests that wait for a review are inside, and what is unresolved stands at the target, with **Nothing unresolved** if there is nothing. If the last answer is old, the page says **When last checked** instead of the present state. Unknown calls link to their list. Keep unreachable, stale and verified apart.

## States

Every page has a designed answer for each of these. None of them looks like another. A page that loads or is empty has its two sides and the wall already, so the frame does not change when the content comes. One that failed has only one plane, because nothing is known of either side. A page asks again every two to five seconds while its content is in motion: events, open calls and reviews, and health. The overview, agents, integrations, policies and a call that has ended ask every ten, because someone else or the verifier can still change what they show. Three pages do not ask for their content again: a review whose call has ended, a list of ended calls, which says when it was loaded, and the policy editor, which must not lose a draft.

| State | What the page does |
|---|---|
| Loading | Names what it loads. The columns appear with places for the rows after 0.4 seconds |
| Empty | Says what will appear here and what brings it about |
| Partial | Says which part is missing. Parts that failed together for one reason share a line. It never counts a missing part as zero |
| Failed | Says what happened, gives the request ID and offers to try again. The ID is not read out, because every answer brings another one |
| Stale | Keeps the last values, says which list, call or page is not current, why, and how old it is. Also when Aegis takes long to answer. A call beside its list has a notice of its own |
| No connection | The header says it, and the numbers in the navigation become `?`. The events say **Connection lost**, or **Updates stopped** if Aegis itself refused or failed. The rows stay and lose their color. Only an unknown effect keeps its amber |
| No access | Says that this role cannot open the page and leads to one that it can |
| Session ended | Clears all evidence in every open tab |

## Interaction checks

- Keyboard navigation reaches every filter, row and dialog. Restore focus on return. Announce changes without moving focus or reading every poll. If the part that has the focus goes away, move the focus to what took its place or to the nearest heading around it. In a list, stay with the row even if it moves. Lead a refused form to its first error, and give the focus back to the control that was pressed.
- On narrow screens show time, action, decision and outcome first. Never hide the target or the expiry in a tooltip.
- Avoid nested grids for simple stacks. WebKit lays out each level again, and six levels froze the page of a review. `pnpm run test:browsers` covers Firefox and WebKit.
- Clear cached evidence on sign-out or session expiry, in every open tab. Avoid sensitive URL parameters, third-party analytics and external fonts. The only browser storage is the page to return to after a sign-in at the provider.
- Keep an unpublished policy draft in memory for the session and say that it exists. Render every value from an agent or a target as plain text, show invisible characters as codes, and disallow framing.
- Verify that a person can trace a disputed action from event to revision, review and outcome within two minutes without database access. Record uncertainty explicitly when the effect is unknown.

**Checked on 24 December 2026.** 499 browser tests run in Chromium against a mock server, and 294 unit tests cover the logic. axe found no WCAG 2.2 A or AA violation on any page or state of the tests in both themes, and no page scrolled sideways from 320 to 1920 pixels. In the lists of calls no word breaks at any tested width from 320 to 1960 pixels, also beside an open call. The signs of the outcomes stay readable in forced colors.

**Not checked on this version.** The complete tests in Firefox and WebKit, every page against the real server, a real screen reader, and the two-minute task with a person who does not know the system. U2 repeats the first two after it replaces the design.
