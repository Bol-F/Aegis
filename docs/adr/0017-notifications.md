# ADR 0017 — Tell reviewers from an outbox, over Telegram first

Accepted · 2026-12-27 · with the approved milestone order

## Context

A review expires, and until now nobody learned of it who did not look at the console. A message to people leaves the installation. It crosses a new trust boundary and can fail, come late or come twice.

## Decision

1. **Outbox.** The transaction that records `approval.requested` also writes a row to `aegis.notifications`. There is no message without a review and no review without its row. A sender in the same process reads the rows with `SKIP LOCKED` and a lease of 30 seconds, so several processes share the work.
2. **At least once.** The sender marks a row as sent after the service confirmed it. If it stops between the two, the message can come twice. It never blocks a request, holds no lock while it sends and has one database connection of its own.
3. **It decides nothing.** A failed delivery changes no review, no call and no event. When a review ends, its row ends with it, and an expired review is not announced late. The log and two counters say that messages do not arrive, and that a review ended without one.
4. **Content.** The message has the agent, the integration, the tool, the resource, the time left and a link to the review in the console. It has no button and Aegis reads no answer from the chat. Whoever wants to decide must sign in. The agent chose the resource, so it is sent as plain text with explicit entities, and Telegram gets no markup to read.
5. **Channel.** One interface with the methods of one message. The only channel is a Telegram bot with one fixed chat. The token is a file in the secrets directory. It is part of the URL of the Bot API, so no error, log or event contains that URL. The sender of the connectors makes the request: verified certificate, checked address, no redirect, no proxy, bounded answer.
6. `aegis notify` sends one test message, so that the operator sees that the chat works before a review needs it.

## Consequences

Everybody in the chat, and Telegram, sees which agent wants to do what to which object. That is why there is no message without a configuration. Who may not see it must not be in the chat. The guide says so.

Whoever steals the token can write messages in the name of the bot, for example with a link to a false console. They cannot approve anything with that. Reviewers should open the console from their own bookmark if a message looks odd.

A chat of a group accepts about 20 messages in a minute, so the sender waits 3.1 seconds after each. When many reviews start at once, some are told late. The pause holds for one process, so several gateways can reach the limit of Telegram. They then wait as it says. `aegis_notification_missed` counts those that ended first.

A release from before M4 does not know the key `notifications` and does not start with it. It writes no rows, so its reviews are not announced after the next upgrade either.

## Rejected

- To send during the request. A slow service would delay or break an admission, and a message could announce a review that was never stored.
- A button that approves. The chat does not prove who pressed it, and [separation of duties](../THREAT_MODEL.md#c8--misleading-human-review--high) needs a person who signed in and saw the exact operation.
- A queue or a second service. PostgreSQL already has the transaction that this needs.
- E-mail first. It needs a mail server, its credentials and rules for spoofing. The interface has room for it.

## Revisit

Reconsider with the second channel, and when one installation needs several chats.
