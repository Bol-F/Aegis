# ADR 0013 — Conditions, groups and limits extend the own engine

Accepted · 2026-12-25 · with the approved M2.5 plan

## Context

A rule named one agent, one integration and one tool. "This agent may read only these incidents, at most 20 an hour, and closing always needs review" could not be written. [ADR 0003](0003-policy.md) names Cedar and OPA as alternatives if the needs grow.

The needs are small: compare the resource and typed arguments with fixed values, name a set of agents, and count calls. The guarantees are not small. Denial comes before review and review before permission. No match denies. A condition that cannot be evaluated never allows. A release that does not know a rule must not skip it.

## Options

Checked on 25 December 2026 in the source: Cedar for Go at its tag 1.9.5, OPA at commit `229de47` of 23 December, and the modules of OPA at its tag 1.23.3. Neither was run or measured here.

| | Own rules | [Cedar for Go](https://github.com/cedar-policy/cedar-go) 1.9.5 | [OPA](https://github.com/open-policy-agent/opa) 1.23.3 |
|---|---|---|---|
| Three outcomes with a review floor | Built in | Only permit and forbid. Review needs a second question or an annotation, and code around it | Free form. The policy author must keep the order |
| A condition that cannot be evaluated | Denies if it could have made the answer stricter | A policy that fails is skipped, also a forbid | A failing function is undefined by default, so a rule that denies does not apply |
| Counting calls | In the admission transaction | Not part of it. The caller passes a number | Not part of it. The caller passes a number |
| Compare two policies for every request | Possible, because a condition answers in few ways | Not in the Go version. Its validator and partial evaluation are experimental, without a promise of compatibility | Not for a general program |
| Who can write a rule | Closed form, checked against the tool | A policy language | A programming language |
| New dependencies | None | The module, Apache-2.0, and two that it needs | 52 direct and 51 indirect modules in `go.mod`, also those for its commands and tests, Apache-2.0 |

## Decision

1. **Extend the own engine.** It is the smallest option that meets the list. Both alternatives would leave the order of the outcomes, the counting and the unclear case to code around them, and those are the parts that can go wrong.
2. **A new version of the document.** `policy/v2` stands beside `policy/v1`. The older version keeps its bytes, its digests and its meaning. The rule kinds of a released version never change, so a later kind needs `policy/v3`. An older release then refuses the document as a whole and never evaluates a part of it.
3. **Conditions.** `conditional@1` compares the resource and named arguments. All of its conditions must hold. The operators are `equals`, `in` with up to 50 values, `at_least` and `at_most`. There is no negation, no prefix and no pattern. Publication checks every name, type and value against the input schema of the tool, so a condition that no request can meet is refused.
4. **Three answers.** A condition answers yes, no or unclear. It is unclear if the request leaves the argument out. An unclear permission grants nothing. An unclear denial or review denies a request that would otherwise get more, with the reserved reason `condition_unclear`.
5. **Groups belong to the document.** `groups` names sets of agents, and a rule names a group instead of an agent. Whoever publishes the policy owns the membership. A change is a new policy revision, so the ledger records it with `policy.published` and its digest, and open reviews end as after every publication.
6. **Limits only deny.** `limit@1` denies once an agent made 1 to 1000 calls of a tool in the minute or hour that just ended. It narrows every permission, so no other rule can go around it. Each agent has its own count, also in a group.
7. **Counting.** A matcher gets the number as an input and stays pure. `enforce` counts in the admission transaction, after a lock that makes the admissions of one agent wait for each other, and only if the number can change the answer. Every call counts that was not denied, whether it succeeded or not. A denied call and a repeat with the same key do not. A review takes its place when the agent asks for it, not again when it resumes, and gives it back if the configuration ended it. The rows are in `calls` already, and an existing index finds them, so there is no counter that could disagree with the ledger.
8. **Discovery.** `tools/list` never hides a tool that some request of this agent may use. The answer is an upper bound. Conditions that exclude each other are not noticed, so a tool can appear although every call of it is refused. It says nothing about conditions, and a used-up limit does not hide the tool. Each call is decided again. The access of an agent in the management API is the same upper bound, and `depends_on_request` marks a tool for which some requests get less.
9. **Preview.** A condition divides all requests into a few kinds. The preview evaluates both policies for one request of each kind, so it finds every difference and can name an example. It shows up to five examples for each pair of decisions and says if there are more. If the rules make too many kinds, it says so and counts the change as wider.
10. **Dry run.** `POST /api/v1/policies/dry-run` decides the newest stored calls again that the draft can affect, under both policies. For each agent, integration and tool it says how many it read, since when, and whether older ones may exist. It uses the arguments that the review and the ledger already hold. A limit sees the calls that were really made before each one. All reads see the same moment. A call over MCP that would need a review counts as denied, because nobody waits for one there. Nothing is simulated, changed or sent.
11. **Rollback.** A release before this one answers 503 `policy_unavailable` while a `policy/v2` document is active, and refuses to start on it. Its `/readyz` answers 503 too. So stop every older gateway before the first publication of `policy/v2`. To go back, first publish a `policy/v1` document, in the console or with `aegis admin publish`, then start the older release. The command makes a stored revision active again under the name of an operator. It says what changes, before and also with the publication. It publishes only if the caller names the active revision, and a refusal points to the difference with that one. It names the version of the stored document and says that open reviews end. There is no migration.

## Consequences

`TestPolicyOfTheMilestone` runs the sentence above from publication to the target. `TestDenyNeverWidens` adds random denials to random policies and never finds a request that gets more. That holds for one request with the same counts. Over a sequence it does not have to: a call that a new rule denies takes no place in a limit, so a later one can pass that would have been denied before.

A limit counts requests, not effects. Up to five reviews of an agent can be open, so up to five approved writes can follow after the limit was reached, and at the same time if they were asked for over hours ([ADR 0016](0016-review-time.md)).

A publication ends open reviews within some seconds, and until then they still take a place. So an agent that asks again at once can be denied by a limit that the ended review had filled. The dry run cannot know that such a review counted, and may then show that call as allowed.

A dry run reads the calls of up to an hour before the ones that it decides again. With twenty agents that made 360,000 calls in that hour it took about two seconds on one PC. Beyond the deadline of three seconds it answers 503. One dry run and one preview run at a time, so votes and revocations keep a free connection.

A group shares its rules and not its limit. Twenty agents with 20 calls an hour can make 400.

Conditions compare text exactly. `INC-01042` and `INC-1042` are two values, even if a target treats them as one object. A list of allowed values is safe against that. A list of denied values is not. A connector should therefore accept one spelling per object.

The arguments of a condition are in the ledger already, because no call may have an argument that its review does not show ([ADR 0012](0012-connectors.md)). The conditions themselves are readable for everyone who can open policies.

A document of 64 KiB with 200 rules is loaded and compiled for every request, as before with 100. The bounds keep that affordable.

After a restore the count starts from the restored calls. An agent can then make calls again that the lost rows had counted.

The console of the release before this one shows the rules of a stored `policy/v2` revision without their conditions. Its comparison ignores them too, so it can say that two revisions have the same rules although one of them has a condition. Compare them in this release before the rollback. If the revision has a rule for a group, the page of that revision cannot be shown, and neither can the page of the next one, because it compares both. The list of policies still works, and so does the page of the next revision with another one to compare, for example `/policies/p6?compare=p2`. The API shows every document. Reload open consoles before the first `policy/v2` publication.

## Rejected

- **A table of groups.** Membership could then change without a policy revision. A reviewer could not tell from the ledger which agents a rule named, and open reviews would need a rule of their own.
- **A counter per agent and hour.** It would be a second record of the same calls, with its own errors after a crash, and a fixed hour lets twice the number through at its border.
- **A limit inside a permission.** Another permission would go around it.
- **A limit per day.** It needs another index to stay fast, and building that blocks writes on a large installation.
- **Prefixes and negation.** Both name objects that nobody listed. A new kind can add them if a customer shows the need.
- **A cache of the compiled policy.** It was not needed for the budget and would be one more thing that can be stale.

## Revisit

Reconsider the engine if a customer brings existing Cedar or Rego policies, or if a real rule needs a relation between two arguments. Reconsider the limits if one must be shared by a group, last a day or count something else than calls. See the [policy contract](../ARCHITECTURE.md#input-and-policy-contract).
