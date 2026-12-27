# ADR 0018 — An agent renews its own token until an end that an operator set

Accepted · 2026-12-27 · with the approved milestone order · amends [ADR 0004](0004-identity.md)

## Context

A REST token lives for 24 hours at most, and only an operator could replace it. The replacement raised the epoch, which ended every open review of the agent. So an agent needed a person every day, at a moment when nothing was open.

## Decision

1. An operator can allow it when they issue a token, with `renewable_days` from 1 to 90. The default is 0. The first token of `seed` is never renewable.
2. `POST /v1/token` on the agent listener replaces the token that the request presents. The request has no body. The new token has the same agent, the same epoch and the same lifetime of at most 24 hours. It never outlives `renewable_until`, and no renewal moves that end.
3. The old token works for five more minutes. An agent that did not get the answer repeats the request with it. It gets at most one token in a minute and otherwise 429, so a loop cannot fill the database.
4. Each renewal ends every other token of the agent at once. If two parties hold the same token and both renew it, the later one wins, and the other gets 401. So a stolen token cannot go on for long beside its owner unnoticed.
5. Open reviews, retry keys and limits belong to the agent and its epoch, so they go on.
6. Disabling the agent and issuing a token as an operator end the whole chain at once, as before. Disabling clears the end of the chain in the database, so enabling the agent does not bring it back. A token that an operator issues while the agent is disabled can be renewed once it is enabled.
7. The enforcement role gets no right to write credentials. One database function does the exchange, checks everything again under a lock on the agent, and keeps the bounds. The configuration lock orders it against every change of an operator.
8. Each renewal is an event, `agent.renewed`, with the public key ID, both ends and never the token. A refused one is `request.rejected` with `not_renewable`.

## Consequences

The most that a thief gets from a renewable token grows from 24 hours to the end of the chain, if the agent no longer runs or never renews. The operator chooses that end. Short chains and an agent that renews often keep the time small. An agent that suddenly gets 401 must be looked at, not only restarted. The [guide](../OPERATIONS.md#tokens-of-agents) says so.

An agent must store the new token before it forgets the old one. If it loses both, an operator has to issue a new one.

After an agent was disabled and enabled again, its last token still works until it ends, at most 24 hours later, as before M4. Rotate it if the reason for the disabling was a leak, best before enabling.

MCP clients are not affected. Their tokens come from the identity provider.

A release from before M4 accepts the renewed tokens until they end, and has no endpoint to renew them.

## Rejected

- Tokens without an end or with a longer one. A stolen token would work for as long, and nobody would notice.
- A second, long-lived refresh token. The agent would store two secrets in the same place, and the more powerful one would be used less, so its theft would show later.
- To end the old token at once. A lost answer would then stop the agent.
- To notice the reuse of an old token and then end the whole chain, as [OAuth recommends for public clients](https://www.rfc-editor.org/rfc/rfc9700.html#section-4.14.2). A repeated request after a lost answer looks the same. The later one wins instead, and the ledger shows both renewals.

## Revisit

Reconsider when agents can prove their workload identity (P6), because then no secret has to be renewed.
