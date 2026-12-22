# ADR 0007 — Sign evidence so a verifier cannot forge it

Accepted · 2026-12-23

## Context

[ADR 0006](0006-evidence.md) first proposed chaining events with HMAC-SHA-256. HMAC uses one key for writing and checking. From P3 an independent customer job verifies the chain, so it would have held a key that can also create valid events. That would weaken the separation the job is meant to provide. Changing the scheme after events exist requires a sealed range and a format transition.

## Decision

Keep the chain, canonical bytes, domain prefix and checkpoints. Replace the HMAC tag with an Ed25519 signature over the same input. The application holds the private key. The verifier receives only the public key, delivered outside the database. A key named in a rotation event is not trusted until its public key arrives the same way. Derive `key_id` from the public key. Use a 64-byte zero predecessor at genesis. Fix the algorithm per event schema and never read it from an event.

## Consequences

A verifier, or anyone who steals its key, can check events but cannot create them. A database-only attacker still cannot forge events. The application still holds the signing key, so a process compromise can still fabricate future events, and this adds no non-repudiation. Tags grow from 32 to 64 bytes. Signing cost is expected to be small against the commit budget but is unmeasured. Bootstrap creates a private and a public key file, and `verify` receives only the public one.

The alternative was to keep HMAC and treat the P3 verifier as trusted to write evidence.

## Revisit

Move signing to a separate service or hardware key when a customer needs protection from a compromised application. See the [verification procedure](../ARCHITECTURE.md#evidence-procedure).
