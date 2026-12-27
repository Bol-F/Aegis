# ADR 0012 — Connectors describe and judge, one package sends

Accepted · 2026-12-25 · with the approved M2 plan · amended by [ADR 0015](0015-github-issues.md)

## Context

The registry held ticket clients, and `admin apply` knew the connector by name. A second connector needed changes in five files outside its folder. The rules for a safe request were part of the ticket client, so every new connector would have had to repeat them, and a forgotten one would have opened the network or sent a write twice.

An integration revision named its connector, its target and its credentials separately. With a second connector, a changed row could have sent the credential of one target with a request that was made for another.

## Decision

1. **Contract.** A connector is one value of `spec.Connector`: its kind with the contract major, its tools, and a function that checks the settings of a target and builds the connector's part of a call. That part describes one request and says what an answer proves. It sees no address and no credential. The effect of a tool decides which credential it needs.
2. **One sender.** `internal/connectors/outbound` is the only package that contacts a target. It holds the rules about the connection, the size and the time, checks the address on every dial, and sends at most one request per call. Two rules about the approved networks stay in the check of the configuration, because they depend on the mode: none of every address, and no loopback in a pilot. It judges an exchange without an answer itself, because that is a statement about the connection: a read has failed, and a write is unknown once its body or an answer has started. Without an answer the transport reports an error only after it has stopped writing, and it starts the body after the headers have left. So a write that failed never left as a whole. An answer can come while the transport is still about to write, and then nobody can tell.
3. **Limited judgment.** The connector judges an answer, and the registry limits what it can conclude. Only a success status with a result confirms a call, the result has every required field of the output schema and no other than its fields, a finished write also needs a valid receipt, and only a client error rules out the effect of a write. Everything else is unknown for a write and a failure for a read. The reason comes from a fixed list. A panic of a connector is a failure before sending, and proves nothing after it. For each connector the registry runs one of these two functions at a time and copies the request and the result before the next one starts. So an author does not have to think about parallel calls. A rule alone would be easy to break, and then an approved write could leave with the content of another call.
4. **A decision covers the whole request.** The registry compares the arguments of a request with what the connector gives to the approval and to the reviewer. If one is missing or changed, or if no event could hold it, the request is refused before a decision, with an event. Only flat, bounded values that the input schema lists are allowed, and the two names that a review adds to its events are reserved. The tools of the ticket connector already keep these rules.
5. **A target speaks one connector.** The configuration of a target can name its `connector` and the `settings` for it. Without a name it is `tickets@1`, as every target was before. An integration can use only a target of its own connector. A target of a connector that the release does not have closes only its own integrations and causes a warning. So a rollback to a release without a connector needs no other configuration file, as [ADR 0010](0010-upgrades.md) wants it for tools.
6. **Settings only narrow.** No event and no approval shows a setting. So a setting may exclude objects but never change what a request means, and the resource of a request names its object completely.
7. **Registration.** Each list of connectors has one line per connector. The import check treats every folder directly below a list as a connector, without a line of its own. A connector may import the contract and a short list of standard packages without I/O.
8. **MCP stays with one integration.** The endpoint serves the integration that the configuration names. A token names only the resource, and a tool name says nothing about the integration, so a second one would need its own address and audience.

## Consequences

The ticket connector sends the same requests and draws the same conclusions. A recording of 121 exchanges, made with the client before M2, proves it. Its tools, their sets and the stored digests are unchanged.

Existing configuration files stay valid. A release before M2 refuses a file with the new keys, so a rollback to one first removes `connector` and `settings` from the ticket targets and every target of another connector.

The registry sees what a connector binds and shows, not what it then writes into the request. Only its own tests and a review can find a connector that sends something else than its arguments.

The import check reads source files. It guides reviewed code and is no sandbox: a connector runs in the process and is trusted like the rest of it.

An object that the settings do not list is refused only after the permit. The ledger then shows a permit and a failure, and nothing is sent. No shipped connector has settings. The first one with a list of allowed objects needs the refusal before the permit.

A policy can still name a tool together with an integration of another connector. Such a call is refused before a permit, but the publication does not warn.

A target with an unknown connector in the right form, such as `ticket@1`, no longer stops the start. It closes the integrations of that target, with a warning, and `admin apply` refuses it. A name without a major version still stops the start.

A connector has no I/O, so its functions wait only briefly for each other. For the ticket connector one took a few microseconds with a usual answer. The worst answer that was tried, 64 KiB with thousands of members, took 1.7 milliseconds on average. One that never returns holds up every call of its kind, but no other connector.

The names of the result fields are checked, and that the values have a JSON form, but not what they say. A connector that copies free text of a target into a declared field hands it to the agent.

A connector gets the status, and with 200 also a body of up to 64 KiB that the target calls JSON. Nobody has parsed it. It cannot see the body of any other answer or the headers of an answer, send a query or several requests, or use another way to authenticate. It cannot take a list or a long text as an argument, because the review does not show one. A connector that needs this needs a change of the contract and a review of the sender.

## Rejected

- A connector with its own HTTP client. Each one would repeat the rules above, and a review could not rely on them.
- Plugins that are loaded at run time. They would let unreviewed code into the process that holds the credentials.
- One MCP address for each integration. A trial changed five files, and only one integration has something to offer today.
- The same tool name in two connectors. A rule and an event name the tool alone.

## Revisit

Reconsider the contract with the first real integration, above all the values in a result, long texts as arguments, a query, the body of a 201, the headers of an answer, renewed credentials and the refusal before the permit. Reconsider the MCP limit when a second integration has reads. See the [connector contract](../ARCHITECTURE.md#connector-contract) and the [recipe](../ARCHITECTURE.md#three-extension-recipes).
