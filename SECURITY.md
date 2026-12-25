# Security Policy

## Supported versions

passbroker has no tagged release yet, so security fixes land on `main`. Once
releases ship, the latest release line receives security fixes and older lines do
not.

## Reporting a vulnerability

Please **do not** open a public issue for a security problem. Report it privately
with a GitHub private vulnerability report: open a draft advisory at
<https://github.com/lolay/passbroker/security/advisories/new>. The report stays
visible only to maintainers until a fix and a disclosure plan are ready.

In your report, please include:

- A description of the issue and the impact you believe it has.
- Steps to reproduce, or the command line and configuration that trigger it.
  Replace any real token, key or code with a placeholder.
- The commit SHA or release you tested against.
- Your operating system and Go version.
- Any suggested mitigation, if you have one.

## What to expect

- We aim to acknowledge receipt within **3 business days**.
- We will keep you informed as we investigate, and will agree the disclosure
  timing with you before publishing a fix or advisory.
- Once a fix lands, we will credit you in the advisory unless you ask us not to.

## Scope

In scope:

- The code in this repo: the `passbroker` CLI, its Claude Code plugin, the
  `session/v1` contract and the fake broker.
- Anything that exposes a token or a session key, gets a grant without the
  person's approval, leaves access behind after a session ends or is revoked, or
  makes the CLI run unintended commands or write outside the files it owns.

Out of scope (please report upstream):

- Vulnerabilities in third-party dependencies, unless passbroker exposes them
  through misuse.
- Issues that require an attacker to already have full access to the machine.
- The behavior of tools passbroker sets up, such as `gcloud`, `gh`, `git`, `aws`
  and `kubectl`.
- The fake broker granting access without real authentication: it is a test
  double, not a broker to run for real use.
