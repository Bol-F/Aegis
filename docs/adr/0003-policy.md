# ADR 0003 — Keep the source of authority deterministic

Implemented · 2026-12-23 · proposed 2026-12-22 · extended by [ADR 0013](0013-conditions-groups-limits.md)

## Context

Two catalog operations need explicit grants and an independently reviewable change. Customer-authored executable policy, a remote evaluator or a model would expand the failure surface.

## Decision

Accept versioned data documents with a closed list of rule kinds. Compile evaluators and connectors into the binary. Review their imports and register them explicitly. Evaluate all matching rules with denial first, review second and permission last. Absence of a match denies. A hard safety floor prevents direct closes. A probabilistic signal can only narrow authority through a deterministic rule.

## Consequences

A published revision is straightforward to test and reference. Changing a rule kind requires a software release. A local evaluator still needs protection against expensive inputs. Keep policy input bounded. In-process plugins share the trust of the host.

## Revisit

Existing Rego or Cedar estates may justify an alternative evaluator. Run it in comparison mode against archived safe fixtures and demonstrate consistent defaults, review floors, timeouts and unknown-state handling. Preserve the external [policy contract](../ARCHITECTURE.md#input-and-policy-contract).

M2.5 needed conditions, groups and limits. [ADR 0013](0013-conditions-groups-limits.md) compares both engines for that and keeps this one.
