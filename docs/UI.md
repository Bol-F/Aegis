# Operator interface

![The overview of the console](images/overview.webp)

The console answers three questions. **What needs me now?** The overview and the queue answer it. **What did the agent try to do, and did it happen?** The events and the page of a call answer it. **Is the evidence sound?** Health answers it. Prefer decisions and actual outcomes to totals. A number or a chart that leads to no action has no place here. The wireframes show the content that each page must have, not its exact layout. Their values are illustrative and IDs are shortened for display only.

## Navigation and access

The navigation stands beside the page and holds **Go to**, the pages, the signed-in identity with its roles and sign-out. On a small screen the first three pages and **Go to** are tabs at the bottom, and the menu beside them holds everything. In a window lower than 26rem they stand below the top line and scroll with the page. The top of the page shows the state of the connection, UTC time and the tenant. In demo mode the tenant is followed by **local demo, synthetic data**. Nothing in it tells a test installation from a real one. There is no tenant picker. **Connected** appears only while the last answer is at most 16 seconds old. After that its age replaces it. **No connection** means that no usable answer arrived, and **Aegis has a fault** that Aegis itself reported an error.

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

**Go to.** `Ctrl K`, on a Mac `Cmd K`, or the button opens a field that leads to a page, an agent or a call. It offers only pages that this person can open. An agent is found by a part of its name in `GET /api/v1/agents`, which is asked only while the field is open. A call opens by its whole ID, because no endpoint looks for a part of one, and the field says so. Nothing is chosen until someone types, uses the arrows or moves the pointer over a place, so Enter does nothing right after it opens. A choice belongs to the place and not to its position, so a name that arrives late does not move it. The field says that a name is missing only after a current answer. It closes with `Esc`, with its button, with a press beside it and when the page changes. It never opens above another dialog, and it stores nothing.

**Open reviews.** Everyone who can open the queue sees the number of open reviews in the navigation and in the title of the page, for example `(4) Policies · Aegis`. If none is open, there is no number. A list that was cut at 100 reviews shows a plus. On a small screen it stands on the tab. A review whose time ran out leaves the number at once. If the number is not known, it says `?` and never 0. While the first answer is awaited, that takes two seconds. A new request is announced only to a reviewer.

**Unknown effects.** Everyone who can open calls sees the number of unknown effects beside Events, in amber, on every page. It says `?` if nobody knows it, and never 0. If Aegis stops answering, a known number stays in amber with a question mark, for example `1?`, because an unknown effect does not go away by itself. If there was none, it says `?`. Reviewers who may not open the calls, or only those of their own agents, learn of the ones that somebody approved from the list of ended reviews. The number beside Events still counts only what the list of that person shows. A new one is announced on every page, also inside an open dialog, as **A call has an unknown effect. Do not retry it.** The number, the line above the events and the overview share one answer, so they never contradict each other. When the open call is settled, they ask again at once.

**Background requests.** A request that a timer caused carries `Aegis-Background: 1` and does not count as use of the session. It counts only if a person moved the pointer, scrolled, clicked or typed since the last request that counted. A part of a page that opens by itself counts only within ten seconds after that. Loading a page, coming back to its window and the first page of the event list always count. So an unattended page reaches the idle limit. Every page asks once a minute whether the session still exists.

## Design system

**The crossing.** Every page has two sides, inside Aegis and at the target, and shows what crossed between them. The wall between the sides is the one bold element. Everything around it stays quiet.

The files are in `web/src/styles`. `tokens.css` holds every color, type size, weight and radius, and the steps of the distances. `components.css` holds the parts, `shell.css` the frame, `list.css` what every list shares, `sides.css` the tables of rules and the pages about one thing, and `manage.css` the rest of agents, integrations, policies and health. The other files belong to single pages or serve all of them. A test fails if any file but the first has a color, a type size or a radius of its own.

| Role | Token | Meaning |
|---|---|---|
| Outside | `--outside` | The ground of the page and the side of the target |
| Inside | `--inside`, `--inside-strong` | The side of Aegis, forms, what is selected |
| Wall | `--wall`, `--nav`, `--action`, `--link` | Ultramarine: the wall, the navigation, the main action, links |
| Confirmed | `--done` | Only for an effect that the target or a receipt confirmed. A test checks each use |
| Refused, failed, dangerous | `--failed`, `--failed-soft` | A denial, a failure, a lost connection, an action that stops something |
| Unknown | `--unknown-fill`, `--unknown-soft` | Only for an unknown effect, and where nobody could check for one |

- **Type.** Mona Sans for text and times, and Geist Mono for IDs, codes and documents. Sizes are 12.5, 13, 14, 15, 16, 19 and 22 pixels. Below a width of 900 pixels, text has 15 and the title of a page 20. The answer above a call has 28 pixels, below that width 24, and beside its list 22. The time left to decide has 38, below that width 24. Two smaller sizes, 11 and 11.5 pixels, serve only the navigation. Weights are 440, 560, 640 and 680. Digits have equal widths.
- **Space.** Steps of 4, 8, 12, 16, 20, 28 and 36 pixels. A row of calls or rules is at least 42 pixels high, one of reviews 48 and one of agents or tools 56. A control is 38, and on a phone 44.
- **Corners.** 6 pixels for a small part, 9 for a control, 14 for a box, 16 for the call beside its list and for a dialog, and round for a tag.
- **Surfaces.** A page lies flat. Only what lies above it has a shadow: the call beside its list, the button for new rows, the decision of a review, a dialog, the menu of a phone. A shadow says little in the dark theme, so there the decision, a dialog and the menu are lighter than the page. The call beside its list keeps the ground of the page and has a thin line around it.
- **The wall has one place.** From a window of 1400 pixels on, the side of the target is as wide on every page of rules, reviews and health, so the wall does not jump from page to page. In a narrower window the tables of one agent and of integrations give it less, and in the narrowest also the queue and the tables of agents and policies, because they need the room. Lists of calls need more room for the outcome and have their own width.
- **Page head.** The title, one line below it that says what the page is for or what is true now, and the actions in a second row at the right edge.
- **Icons.** Phosphor, as lines in one color. The page that is open has the filled one. The shapes for an outcome are drawn for Aegis and belong to no set.
- **Buttons.** One main action in blue. A plain button has a frame, a quiet one has none. The button that leads on from a vote or an outcome is grey until the form is complete, and still says what is missing when someone presses it. The button that confirms in a dialog ignores a press in the first half second. Otherwise the second press of a double-click on the button before it would confirm what nobody has read. A button that leads to something dangerous has a red frame, and the one that does it is solid red. The one that confirms a rejection, a rotation or a policy that gives more access is dark and not red, because it stops nothing that runs safely. Each has the states hover, focus, pressed, disabled and busy.
- **Motion.** The call slides in within 160 milliseconds, and a change of color takes 120. Nothing moves for someone who asked for less motion.
- **Themes.** Light and dark have their own values for each role. The system decides which one is shown.

**Rules are gates.** A rule is no call, so its line looks different. A thin arrow in ink goes through a gap in the wall if a rule lets calls pass, two bars hold it before the wall if a person must review, and one bar ends it if Aegis denies. It is never green, because nothing happened yet. The line of a call is solid up to the wall and dashed only behind it, where no reliable answer came back. Tests check on ten pages that no other line is dashed, and that health dashes its line only while its answer is old. The chain of the signed evidence is no such line. It is dashed after an event that is not verified yet. Agents, integrations and policies use the drawing of a rule, and health draws the present state of dispatch in the same way. If the page does not know a decision, it draws a closed wall. The list of agents closes the wall too for an agent without a working credential, and the page of integrations for a tool or an integration that is switched off. The page of one agent and the tables of rules show only what the policy decides. There a rule that a stricter one overrules has a closed wall, and the table names that stricter rule. On health the wall is open only while the last answer is current, Aegis is ready and dispatch is open. While that answer is old, the line before the wall is dashed and grey.

The list of calls has four layouts, and its own width decides, not the width of the window: with the sequence number, without it, two lines for each row, and three lines on a phone. On a phone the lists of agents, rules and reviews have no wall. Each row is a block of lines that names its target in words, because a strip for one name took a third of the screen. A row that opens something ends with a small arrow where the list is wide. The call has two: the path runs from left to right on a page and from top to bottom in a panel or on a phone.

## Words and shapes for an outcome

The path of a call and the ended reviews use these words. The heading of a call and the rows of a list say the same in fewer, such as **No answer yet** or **Effect unknown**. Color repeats the words and never stands alone. The lists, the reviews and the path of a call draw no sign of an outcome at the target if nothing was sent. So the two rings for that appear only beside the heading of a call: the one with two bars while an approval waits for the agent, and the one with a bar if Aegis stopped the call after its permit.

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
| An operator settled it, but this release does not know how | Settled by an operator. This page does not know whether it happened | Ring with a dot. The path is dashed behind the wall | Ink |
| A state that this release does not know | Treated as unknown and named | As above for no reliable answer | Amber |

Green means that the target or a receipt confirmed the effect. An approval is not an effect. Amber marks an unknown effect, and the line that says that nobody could check for one. It marks nothing else. A decision is a tag with a frame and a line icon. In the ended reviews and beside the heading of a call it has no frame. Only the icon of a denial or a rejection and the bar that ends the path are red, because that is the normal work of Aegis and not a fault. In the lists that bar is red only after a denial or a rejection, and grey otherwise. An outcome has a solid shape and never a frame, so nobody takes an approval for an effect. An event says what was true once, so a page that needs the present state asks for the call or for the list by state and never derives it from old events. If the first decision of a call lies outside the events that are loaded, its row says **Decided earlier**.

## 1. Overview

```text
3 things need a person
Most urgent first. Checked at 12:00:04 UTC, and again every 10 seconds.

+-- <?> Did resolver-bot close INC-1987?   23 min --+  +-- 4 requests wait for a reviewer --+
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

Each line names one fact, who can act and the place where it is settled. There is no score. What was checked and needs nobody stands below in a short list, which also names an integration that is switched off. The latest calls follow as the rows of the events. **Nothing needs a person** appears only if every source answered. If one failed, or is overdue while its last answer is old, the page says which check is missing and when it last worked. It then counts only the lines that a current answer confirms, and says of the others that they may be settled by now. Until the first agent has called, the page shows the steps to the first governed call and marks the finished ones.

## 2. Events

![The events, with one unknown effect](images/events.webp)

```text
Events   12 calls so far. Newest first.                                  Connected 12:00:04 UTC
[All events]  Effect unknown 1  Waiting for a reviewer 4  Denied        [Filter] [Pause updates]
<?> Effect unknown. Do not retry. Did resolver-bot close INC-1987?              [Open the call]
                                                     wall
Time, UTC   Agent         Asked to         Inside Aegis  ||  At the target              Call ID
12:00:02    triage-bot    Close INC-1042   (Denied)---|  ||  Nothing sent              0dc1…76c9
11:59:58    triage-bot    Read INC-1042    (Allowed)----------- (v) Succeeded          3954…d6aa
11:46:10    resolver-bot  Close INC-1987   (Approved)----- - -  <?> Effect unknown     2e72…c79a
```

The rows come first. Four links above them answer the questions people ask most, and the number of unknown effects stands in the second. A call with an unknown effect also stays on top of the list, however old it is, and on a large screen it stays in view while someone scrolls. Its button only opens the call, or the list of them if there are several. The one blue button that records an outcome is in the form. If nobody could check for one, the line says **Unknown effects are not checked**. The filters open on request, and each active filter is a label that removes it. All of them are in the address. A filter narrows the marked list and does not take the mark away. On a screen of 390 by 844 pixels at least five whole rows fit. The line in each row shows how far the call got. The names of the two sides stand above the rows, also on a phone. The wall opens only where something went through. The reason for a denial stands inside, beside the decision, because Aegis gave it. The list by state looks the same, and two of the four links lead to one. There a choice beside the links leads to the states that have no link. It is named **Other states**, or **State now** while one of them is open. From the events a link in the filters leads to that list. While updates are paused, the line below the title says so and counts what waits. If the feed fails meanwhile, it says that newer events are not checked, or that at least so many wait.

From a width of 1000 and a height of 480 pixels a call opens beside its list, so that calls can be compared. The list keeps its filters and its updates, and the row that was pressed stays under the pointer when its call opens and closes. The arrows lead to the next call, Escape or the cross closes it, and another button gives it the whole page. Each call starts at its title. Escape never closes a form that someone fills in, and a filter that closes the call keeps the keyboard. A list belongs to the person who opened it. When someone else signs in, the call opens without it, also after the page was loaded again. If the window gets too narrow for both, the call stays and keeps the keyboard. On a smaller screen the call is a page of its own.

Load the newest page of `GET /api/v1/events` without a cursor, use `before_seq` for older events and poll every two seconds from `next_after_seq`. Deduplicate by event ID. Group events by call ID. Keep events that belong to no call as rows of their own. One page examines a bounded number of events. If a filtered page is empty but has more, say so and offer to search further. New events move the rows only while the list is at its top. After someone scrolls into the list or pauses it, they wait behind a button that counts them. Only the events of a change that this person made still appear. On loss of connection freeze the last rows and show their age. Never replace a failed fetch with zero events.

## 3. Call

```text
<?> Effect unknown. Do not retry.
resolver-bot tried to close INC-1987
Nobody can say yet whether it happened. The request may have reached the target, …

+-- Record the outcome --------------------------------------------------------+
|  Sending this again could repeat the change.                                 |
|  1 Copy this call ID.                  3 What did you find?                  |
|  2 Look it up at Lab ticket service.     ( ) It happened                     |
|    Open the ticket at its source         ( ) Nothing happened                |
|                                          ( ) I found no receipt              |
|                                          [Receipt reference]  [Continue]     |
+------------------------------------------------------------------------------+

Inside Aegis                                            ||  At the target
Request ---- Decision ---- Review ---- Dispatch --------- - <?> Effect unknown

Signed evidence   [Show safe event fields]                Recorded facts
```

The heading gives the outcome in the words of the lists, and then who tried what. The sentence below it says whether it happened. If Aegis or a reviewer ended the call, or a review is open, the sign beside the heading is the one of that decision in the lists. The next step for this person comes before everything else: the form for an operator, **Needs an operator** for an analyst, the link to the review for a reviewer. The path from the request to the outcome keeps the border between Aegis and the target.

An operator records what the receipt shows. The form leads there in three steps and says how long the call has had no answer. If somebody reviewed the change and the installation configures a link, its ticket is linked there. Each choice says what a person must have seen for it. The third one, **I found no receipt**, cannot be recorded. It says to leave the call open and to ask the person who runs the target, because a missing receipt does not prove that nothing happened. The form says that recording sends nothing to the target. If the link to the ticket could not be read, it says that and offers to try again. A dialog repeats the call, the resource, the choice and the receipt, and says that nobody can change a record later. Without a receipt the call stays open. If someone else was first, or the answer was lost, the page says whose record is stored and what became of the own one, also if that record arrives later. Never offer to send again.

Keep the recorded verdict separate from any later preview. A `call.permitted` event proves authorization only. Evidence badges distinguish **No checkpoint**, **Verified through sequence N**, **Newer events unverified**, **Verification unavailable** and **Mismatch**. On a call, what is missing comes first: **Not verified yet** if the verifier has reached none of its events, and never a badge that starts with verified. Show verified only if a report of the independent verifier covers the event. **Mismatch** also appears if a stored event has no valid signature or the call differs from its events. Do not render raw prompts, markup, credentials or untrusted trace data.

## 4. Reviews

On narrow screens, the summary above the queue tells reviewers how many approved changes have an unknown effect and warns them not to retry.

![One request that waits for a reviewer](images/review.webp)

```text
Reviews                                                              4 open
Requests expiring soonest appear first.

01:35  Close INC-2051  resolver-bot   ticket-team   12:02:15   [Review]---|| ||  Lab ticket service
04:20  Close INC-2048  resolver-bot   ticket-team   12:05:00   [Review]---|| ||  Lab ticket service

resolver-bot asks to close INC-2048
(agent)----------------------------------------------------------|| ||        (target)
resolver-bot    (Review required)  No action sent  Expires 12:05:00 ||  Lab ticket service
What you are deciding                  04:12 left to decide         ||  Nothing sent yet
Change       Status to closed          Close INC-2048               ||  If you approve
Incident, version, destination,        ( ) Reject request           ||    The agent may make …
operation, requester, owner, policy    ( ) Approve this exact change||  If you reject, or time …
[Show safe evidence]                   Reason […]    [Continue]     ||    Nothing is sent. …
```

The queue has no bulk action and no selection. Each row has a button that only opens the review. It says **Review** if this person can decide, and **Open** if not. A reviewer then reads the reason below the request. The first one that this person can decide has the main color. Below two minutes the time left is marked. If an approval led to an unknown effect, a line between the queue and the ended reviews says so until an operator settles it. What waits for a decision comes first, because it runs out. In a narrow or low window and above a long queue, where that line can be out of view, the head of the page says it too. If the open reviews cannot be read, the line itself links each of these changes. The ended reviews show when each one was decided, or when it expired without a decision. The page of a review says beside the agent if another of its changes has an unknown effect. A row holds its place until ten seconds after someone last moved the pointer over the list, touched it or used the keyboard in it. After that a new request can move the rows, also under a resting pointer. A click on a row only opens the review. New requests wait behind a button, and a review that ended reads **No longer open**. Its row has no line, because the list below says how it ended. That stays so when it was the last open request.

On a screen of 1024 by 768 pixels or more, everything that a decision needs fits without scrolling. On a phone a bar at the bottom keeps the change, the time left and **Decide** within reach of a thumb, so that the request is read first. **Decide** opens the choices in the same place and puts the focus on the first of them, and what was chosen stays when the bar is closed again. Nothing in it moves when someone chooses. While someone decides, the change, the target and the time left stay in view. In a window lower than 36rem, such as a phone held sideways or a page at 400% zoom, they stand in two short lines that stay at the top while someone fills in the form. The page says that the agent named the values and that Aegis checked only their form. Nothing is preselected, and **Continue** gets the main color only when a decision and a reason are there. The person chooses a decision, then a reason that fits it, then confirms in a dialog that repeats destination, resource and change. Fetch the review again before showing the dialog. Submit one conditional vote. If the answer is lost, ask for the state before offering anything. If the approval arrived and ended before the agent used it, say that it was recorded. On 409, 410 or 412 show what changed. If someone else decides or the time runs out while the dialog is open, say so there and disable it.

After an approval show **Approved, waiting for agent** and until when it can be used. After its use show what happened to the call. Never show an approval as completed. The side of the target follows what is known: while Aegis does not answer it says **Nothing sent when last checked**, after the deadline it no longer says what an approval would do, and while the answer to a vote is lost it says **Not known now**. A person who cannot decide reads why. After a decision a reviewer gets a link to the next open review. A link opens the ticket at its source if the installation configures one. Aegis never shows ticket text.

## 5. Agents, integrations, policies and health

![The rules in force and the revisions of the policy](images/policies.webp)

- **Agents.** The list is in the order of the names, with the disabled agents last. It shows for each agent its owner, its credential, its last call, how many tools it may use, may use after a review or is denied, and the integration behind them. If a call of the agent has an unknown effect, its row and its page say so. A date more than 300 days ago has its year. The page of one agent has each tool in words, the decision, and why. If the decision depends on the request, the page shows the most that a request can get and says so, because conditions can also exclude each other, and the list says **possibly allowed**. **Disable agent** is the only red button there. A credential shows when it ends, with **Ends soon** in the last four hours. After a registration or a rotation the dialog shows the token once, together with an example request that holds a variable in place of the token. Never log or store the token. If the answer to a change was lost, the page reads the agent again and says whether the change is there. After a rotation it cannot know that, so it says to rotate again.
- **Integrations.** The approved label, the revision, the tools in words and whether they match this release. Show that a secret is set, never the secret, an internal address or a free destination field.
- **Policies.** The page starts with the rules that decide now, read from the active revision, and lists the revisions below. Rules stand together by agent. The page shows the first eight, with a link to all of them. On the page of a revision they can be searched from eleven rules on. A sentence counts them by decision. The page of a revision starts with what it changed, because that is the question of the person who checks it, and its rules follow. A line counts the changes and how many of them grant more than before, and those come first, the ones without a review before the ones with it. Both revisions are read as a whole for that. A deny that is gone grants more if another rule then decides, and a new rule grants more only if it is the one that decides. More than ten changes are listed only on request. Publishing needs the current ETag. A revert creates a new revision. A rule with a condition or a limit says in words when it applies, and a group names its members. The table cuts a list of values or of agents after the third, and one click opens it. The search reads every value, also those that are cut. The limit of a group says that it counts the calls of one agent. A rule that this console cannot explain says so, and so do the whole table and the comparison if the version of a document is unknown. The comparison of two revisions reads whole rules and groups. It never cuts a list, and if a changed list has more than three values it names below it the values that were removed and added. It does not say that a rule with a condition grants more or less, because that depends on the request. The preview says it, with examples for each difference and with the limit at which it begins or ends, counts the further values that an example stands for, says if more requests change in the same way, and calls a change that Aegis could not compare **Possibly more access**. The editor has two forms: rows for `policy/v1`, and the whole document as text for `policy/v2`. **Add conditions or limits as text** leads from the first to the second. The text is sent as it stands there, character for character, after a check that it is JSON at all, and a problem names the rule and the field. A name in the place of an ID is one of them. After the preview, **Try recent calls** shows which stored calls the draft would decide differently. For each agent and tool it says how many calls it tried, since when, and that older ones were not tried. The page of an agent calls a decision that depends on the request the most that an agent gets. The preview in the editor compares decisions only. A changed reason code does not appear in it, and the preview says so if no decision changes. The page of a revision lists a changed reason code as a changed rule.
- **Health.** Dispatch, evidence, timings and the requests that wait for a review are inside. The number of unknown effects stands at the target, then what waits for an answer, with **Nothing unresolved** if there is nothing. If the last answer is old, the page says **When last checked** instead of the present state. The timings say how many calls Aegis answered since it started, and above 2,048 that each line covers its newest 2,048 at most. A write that waits for a review counts when it gets that answer, and again when the agent repeats it. They say that no call reached the target yet instead of a time of zero. Two more sections count what Aegis refused before a decision, and its own faults. Both start again at zero when Aegis restarts. Unknown calls link to their list. Keep unreachable, stale and verified apart.

## States

Every page has a designed answer for each of these. None of them looks like another. A page that loads or is empty has its two sides and the wall already, so the frame does not change when the content comes. The overview has them only until its content comes, and the policy editor never. On a phone it has only one plane. A page that failed has only one plane too, because nothing is known of either side. The lists of calls keep their two sides and the names of the columns in each of these states, except while a developer's list found nothing yet in a long history. A page asks again every two to five seconds while its content is in motion: events, open calls and reviews, and health. The overview, agents, integrations, policies and a call that has ended ask every ten, because someone else or the verifier can still change what they show. Three pages do not ask for their content again: a review whose call has ended, a list of ended calls, which says when it was loaded, and the policy editor, which must not lose a draft.

| State | What the page does |
|---|---|
| Loading | Names what it loads. Places for the rows appear after 0.4 seconds. The lists of calls have the names of their columns at once |
| Empty | Says what will appear here and what brings it about |
| Partial | Says which part is missing. Parts that failed together for one reason share a line. It never counts a missing part as zero |
| Failed | Says what happened, gives the request ID and offers to try again. The ID is not read out, because every answer brings another one |
| Stale | Keeps the last values, says which list, call or page is not current, why, and how old it is. Also when Aegis takes long to answer. A call beside its list has a notice of its own |
| No connection | The header says it, and the number of open reviews becomes `?`. A known number of unknown effects stays with a question mark. The events say **Connection lost**, or **Updates stopped** if Aegis itself refused or failed. The rows stay and lose their color. Only an unknown effect keeps its amber |
| No access | Says that this role cannot open the page and leads to one that it can |
| Session ended | Clears all evidence in every open tab |

## Interaction checks

- Keyboard navigation reaches every filter, row and dialog. Restore focus on return. Announce changes without moving focus or reading every poll. If the part that has the focus goes away, move the focus to what took its place or to the nearest heading around it. In a list, stay with the row even if it moves. Lead a refused form to its first error, and give the focus back to the control that was pressed.
- On narrow screens show time, action, decision and outcome first. Never hide the target or the expiry in a tooltip.
- Avoid nested grids for simple stacks. WebKit lays out each level again, and six levels froze the page of a review. `pnpm run test:browsers` covers Firefox and WebKit.
- Clear cached evidence on sign-out or session expiry, in every open tab. Avoid sensitive URL parameters, third-party analytics and external fonts. The only browser storage is the page to return to after a sign-in at the provider.
- Keep an unpublished policy draft in memory for the session and say that it exists. Render every value from an agent or a target as plain text, show invisible characters as codes, and disallow framing.
- Verify that a person can trace a disputed action from event to revision, review and outcome within two minutes without database access. Record uncertainty explicitly when the effect is unknown.

**Checked on 25 December 2026.** 640 browser tests run against a mock server in Chromium, Firefox and WebKit, and 332 unit tests cover the logic. WebKit skips the two about forced colors. axe found no WCAG 2.2 A or AA violation on any page or state of the tests in both themes, and no page scrolled sideways from 320 to 1920 pixels. In the list of events no word breaks at any tested width from 320 to 1960 pixels, and from 1000 pixels also beside an open call. Only a code with an underscore may break. The signs of the outcomes stay readable in forced colors. Against the real server an operator and a reviewer took four changes to their end in all three browsers: done, unknown and settled as happened, unknown and settled as not happened, and rejected.

**Not checked.** A real screen reader, Safari on an Apple device, and the two-minute task with a person who does not know the system.

## A first visit

Five minutes with a person who has never seen Aegis show whether the console explains itself. [CONTRIBUTING.md](../CONTRIBUTING.md#commands) says how to start it with synthetic data. Give the person the page after the sign-in as `demo-operator`, no explanation, and these tasks. Do not help. Write down what they say and where they stop.

| Minute | Say this | It worked if they |
|---|---|---|
| 0 | "This is a gate between software agents and the systems they want to change. What needs a person right now?" | name the change to INC-1987 within ten seconds, and that nobody knows whether it happened |
| 1 | "What would you do about it? What would be wrong to do?" | open the call, would look for the receipt, and say that it must not be sent again |
| 2 | "You found no receipt. What now?" | leave the call open and ask someone, and do not choose **Nothing happened** |
| 3 | "Open **Events**. Did a call get through in the last minutes? Did it change anything? Was anything refused?" | point at the green sign of **Read INC-1042** and say that it only read, and at a line that ends before the wall, such as **Close INC-1042** |
| 4 | Sign in as `demo-reviewer` only now, because INC-2048 expires about four minutes later. "Decide about INC-2048." | say what would change and where, look at the ticket or ask for it, and find the reason and the two steps. The link to the ticket leads nowhere in the demo |

Afterwards ask: "What do the blue bar and the lines mean?" and "Would you trust this page? What is missing?" It failed if they take an approval for a finished change, or if they would send INC-1987 again.
