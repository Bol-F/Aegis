# Security

## Report a vulnerability

Do not describe the vulnerability in a public issue. If the **Security** tab of this repository offers **Report a vulnerability**, use it. If it does not, open an issue that says only that you want to report a vulnerability, and wait for a private way to send the details.

Please include the version or commit, the steps to reproduce it with synthetic data, and what an attacker gains.

Only the newest state of `main` gets fixes.

## What Aegis protects

Aegis decides about calls that go through it. It does not protect a system that an agent can reach another way, and it cannot tell whether a permitted call is a good idea. The [threat model](docs/THREAT_MODEL.md) lists risks, controls and gaps, and the [roadmap](docs/ROADMAP.md#known-limits) the known limits.
