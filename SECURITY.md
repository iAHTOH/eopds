# Security Policy

## Supported versions

We release fixes for the latest stable release line. Older releases may not
receive security patches.

| Version | Supported          |
|---------|--------------------|
| 0.1.x   | :white_check_mark: |
| < 0.1   | :x:                |

## Reporting a vulnerability

**Please do not open a public issue for security problems.**

Report privately via GitHub's [private vulnerability reporting][pvr]:

1. Go to the **Security** tab of this repository.
2. Click **Report a vulnerability**.
3. Describe the issue, how to reproduce it, and the affected version / commit
   (see the `version` and `commit` fields in `/healthz`).

[pvr]: https://github.com/iAHTOH/eopds/security/advisories/new

If private reporting is unavailable, contact the maintainer through the
e-mail listed on the GitHub profile of the repository owner.

### What to include

- Affected version (`/healthz` → `version`, `commit`) and deployment
  (Docker image tag, database: PostgreSQL / SQLite).
- Step-by-step reproduction or a minimal proof of concept.
- Impact assessment (what an attacker could read/modify/do).
- Any relevant logs, but **redact secrets** (passwords, tokens, cookies,
  e-mail addresses).

### Our commitment

- We aim to acknowledge a report within **7 days**.
- We will keep you informed about the fix timeline.
- We credit reporters in the advisory unless you ask to stay anonymous.

## Scope

In scope:

- The EOPDS server (`cmd/eopds`, `internal/*`), its HTTP interface, OPDS feeds,
  the installer, authentication, CSRF, and the mail subsystem.
- Official Docker images published to `ghcr.io/iahtoh/eopds`.

Out of scope:

- Vulnerabilities in third-party dependencies — report them upstream; we track
  them via Dependabot.
- Misconfiguration of the operator's environment (weak DB passwords, exposed
  admin interfaces without TLS, etc.) — see `docs/`.
- Denial of service by resource exhaustion without a security impact.

## Hardening notes

Operational security guidance (TLS reverse proxy, secrets handling, CSRF
design, etc.) lives in [`docs/security.md`](docs/security.md) and
[`docs/deploy/`](docs/deploy/). There is **no default database password**;
compose refuses to start until `EOPDS_DB_PASSWORD` is set.
