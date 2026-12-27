# ADR 0015 — Read GitHub issues, and settle what an open service changes

Accepted · 2026-12-27 · with the approved milestone order · amends [ADR 0012](0012-connectors.md)

## Context

Every target so far was a private service with known addresses, and its answers held only fixed fields. GitHub is a public service. Its addresses change, one credential reaches many repositories, and anyone can write the text of an issue. The connector contract also had two open points: an object that the operator did not list was refused only after a permit, and a connector could not see why a target answered 403.

## Decision

1. **Scope.** `github@1` has one tool, `issue.get`, and needs the setting `repositories` with 1 to 100 names. There is no wildcard. An agent names an issue as `owner/name#number`, in small letters only. GitHub ignores the case, so a second spelling would pass a rule that denies the first.
2. **The list counts before the permit.** A connector says whether the settings of a target include the object of a request. Enforcement asks after the policy and inside the transaction. A call for another object is denied as `resource_not_listed` with an event. It gets no permit and no review, and it does not count towards a limit. A review whose object left the list ends with that cause when the agent uses it. The connector checks the list once more when it builds the request.
3. **Network.** A target has either `networks` or `public: true`, never both. A public target may dial every address on the internet and no other. The sender still checks each dial, follows no redirect and uses no proxy. It refuses the special-purpose ranges of [IANA for IPv4](https://www.iana.org/assignments/iana-ipv4-special-registry/) and [IPv6](https://www.iana.org/assignments/iana-ipv6-special-registry/), and ranges that carry another address inside. The rule for private targets is unchanged. What protects the credential on a public target is the verified name in the certificate. Without `root_ca` such a target trusts the public roots of the machine.
4. **Untrusted text.** By default the answer holds only the issue, its state, whether it is locked and the time of the last change. The operator can set `text` to true. Then the answer also has `untrusted_title` with up to 1 KiB and `untrusted_body` with up to 8 KiB, without invisible characters. The names, the descriptor and the MCP hint `openWorldHint` say that the text is no instruction. Aegis never stores or logs it.
5. **Credential.** A [fine-grained personal access token](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens) that may only read the issues of the listed repositories. It can still read public repositories, so the list in Aegis is what limits an agent. The [guide](../OPERATIONS.md#read-github-issues) says how to replace it.
6. **Answers.** The request names the API version `2026-03-10`.

| GitHub answers | Reason |
|---|---|
| 200 about the requested issue | `completed` |
| 200 about a pull request, 301, 308, 404 or 410 | `target_not_found` |
| 429, or 403 with `Retry-After` or no requests left | `target_unavailable` |
| 302, 307 or 5xx | `target_unavailable` |
| 401, another 403, another 4xx | `target_rejected` |
| 200 about something else, or not readable | `target_response_invalid` |

7. **Size.** A connector can ask for answers of up to 512 KiB. GitHub needs all of it, because a body can have 65,536 characters and each can take six bytes or more. The others keep 64 KiB. A result for the agent stays below 32 KiB.
8. **A rule without effect.** The preview and the dry run warn if a rule names a tool that its integration does not offer. The policy stays valid, because an old one must still compile after an integration moved to another connector.

## Consequences

The denial tells an agent that the operator did not list a repository. It does not tell whether the repository exists. The policy speaks first, so an agent without a grant learns only `no_grant`.

All agents of one integration share its list and its token. A condition of a policy can name single issues, but not a repository. So groups that may read different repositories need an integration, a target and a token each.

A name that resolves to a public address of someone else gets a connection, but no request, because the certificate does not fit. Networks that reach the internet only through a proxy or through translated addresses such as `198.18.0.0/15` do not work with `public`.

Prompt injection stays possible with `text`. Aegis marks the text and cannot make an agent obey the mark. HTML comments stay in the body, although GitHub does not show them on the page. The protection is what the agent may do next: a write still needs a review.

GitHub reports a private repository without access and one that does not exist in the same way, so Aegis cannot tell them apart. A secondary limit without the two headers looks like a refusal. An expired token looks like `target_rejected`, and Aegis does not warn before its end. When GitHub ends the API version, it answers 410, which looks like a missing issue. The version from 2022 is supported until March 2028, and the end of this one was not announced on 27 December 2026.

A token has 5,000 requests per hour in total. A policy limit for each agent keeps one agent from using all of them.

A release from before M3 does not know the key `public` and does not start with it. It serves everything else if that target is taken out of the configuration. Stored events of `issue.get` stay valid.

## Rejected

- The published address ranges of GitHub in `networks`. They still work, but GitHub changes them and advises against such lists. A forgotten update would look like an outage.
- A wildcard for all repositories of an owner. A new private repository would be readable without a decision.
- Text always or never. Always would hand hostile text to agents that need only the state. Never would make the tool useless for triage.
- A filter that looks for injected instructions. It fails open on every new phrasing. Detectors are planned for P5 and get no authority.
- A GitHub App. Its tokens live for an hour, but the process would have to hold a private key and renew tokens. It is the better choice for many repositories, so reconsider it then.
- Two tools, one with and one without the text. The policy could then choose per agent. The setting is simpler, and an integration for each group gives the same result.

## Revisit

Reconsider with the first write to GitHub, with a second integration that has reads over MCP, and before GitHub ends the API version.
