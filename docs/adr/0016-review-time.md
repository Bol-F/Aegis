# ADR 0016 — Reviews get a configurable time, and their use a time of its own

Accepted · 2026-12-27 · with the approved milestone order · amends [ADR 0005](0005-dispatch.md) and [ADR 0008](0008-mvp-contracts.md)

## Context

A review and the use of its approval shared five minutes. A database constraint fixed that number. A reviewer who is not looking at the console at that moment misses it, and one who approves in the last seconds leaves the agent no time.

## Decision

1. The configuration has `reviews.minutes`, the time to decide, and `reviews.use_minutes`, the time in which the agent may use an approval. Both are 5 without a setting. The hard bounds are 1 minute to 8 hours, and 1 minute to 1 hour.
2. The time to use starts with the vote. The database sets it from its own clock in the trigger that guards every change of a review, so neither the console nor an older release can give more.
3. Each review stores the times that applied when it was asked for. A change of the configuration counts for new reviews only.
4. The bounds are constraints of the table too. A review without `use_for` comes from an older release and keeps the old meaning: five minutes for both together.
5. Everything else stays. A vote and a use check the agent, the owner, the reviewer, the policy and the integration again. A longer time gives more time for these to change, and any change still ends the review.

## Consequences

An approval can be up to an hour old when it is used, and a review up to nine. The write still needs the version of the object that the reviewer saw, so a changed object is refused by the target.

A limit of a policy counts a request when it is made, not when its approval is used. With long reviews an agent can collect up to five approvals over hours and then use them within minutes, also with a limit of one an hour.

Open reviews hold their resource: a second request for the same object is refused with `review_pending` until the first one ends. With eight hours that can be a working day. An agent has at most five open reviews, as before.

A release from before M4 does not know the key `reviews` and does not start with it. Take it out first. That release then keeps the deadlines that are stored.

## Rejected

- No upper bound, or one in the configuration only. Whoever can write the configuration could then keep an approval alive for weeks.
- One time for both, only longer. The agent would get what the reviewer left over.
- A time for each rule of a policy. It changes the policy document, which M2.5 has just released. Reconsider it when two tools need different times.

## Revisit

Reconsider when a customer needs reviews over a night or a weekend.
