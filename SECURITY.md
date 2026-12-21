# Security policy

## Supported versions

Security fixes land on the latest release line only.

| Version | Supported |
| --- | --- |
| 0.2.x | ✅ |
| < 0.2 | ❌ |

## Reporting a vulnerability

Please **do not** open a public issue for security problems. Use GitHub's
private reporting: the repository's **Security** tab → **Report a
vulnerability**, or
<https://github.com/arnavsharma990/token-bucket/security/advisories/new>.

Include a description and impact, a minimal reproduction, and the affected
version/commit with your Go version and OS. You can expect an
acknowledgement within a few days and a fix or mitigation plan for confirmed
issues. Credit is given unless you prefer to stay anonymous.

## Scope

Areas of interest:

- correctness of the limiter under concurrency (over-admission, races,
  deadlocks),
- HTTP middleware input handling (headers, key derivation, spoofing),
- RESP client parsing and Redis store handling of untrusted server data,
- denial of service through unbounded work,
- snapshot/state corruption in stores.

Out of scope: deployments that expose `ratelimitd` to the public internet
without authentication (it is a development/control-plane service), and
issues in dependencies (there are none outside the Go standard library).
