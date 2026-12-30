# Fake broker

Status: approved 2026-12-24 (the Owner's review). Owner: not needed. Built (roadmap
m3 s2 to s4): every session/v1 route, the person's side as Go methods, a control API
and an approve page, the scenarios, the flags, `--tls` and `make fake-run`, and it
passes the conformance suite. Planned:
real tokens (`--provider-source`, m5). `--state` isn't planned.

A broker that speaks [session/v1](session-v1.md) from memory, so the CLI can be
built, tested and demoed without the commercial service, a Passbroker account, a
phone or any cloud. It is also the reference implementation the conformance suite
is first proven against.

## What it is

- **A package**, `api/internal/fakebroker`: `fakebroker.New(opts) (*Broker, error)`
  returns an `http.Handler` with every session/v1 route, plus the person's side as
  methods (`Approve`, `Deny`, `EnterCode`, `RevokeSession`, `Refuse`, ...), which the
  control API calls too. The error is for options that contradict each other.
  Tests under `api/` start it in-process with `httptest.NewServer`, so they need no
  ports, no network and no build step. Go keeps `cli/` from importing it, so how
  the CLI's tests run it is open (Q2).
- **A binary**, `api/fake/cmd/fakebroker`, for hand testing, demos and other people's
  CI. `make build` builds it with the CLI, and `make fake-run` builds, then
  serves on `127.0.0.1:8787` ([cli.md](cli.md) "Makefile") and prints
  the line to export: `set -x PASSBROKER_URL http://127.0.0.1:8787` when `$SHELL` is
  fish, and `export PASSBROKER_URL=http://127.0.0.1:8787` otherwise. (Fish's form
  sets nothing in bash or sh, and says nothing either, so the CLI would talk to the
  hosted broker.) What it can't tell a client, such as why it answered `500`, it logs
  to stderr with the request's id and the route's pattern (not its path, which can
  hold a user code), never with a token, a code or a proof.
  `FAKE_ARGS` passes flags through (`make fake-run FAKE_ARGS="--listen
  0.0.0.0:8787 --tls"`). No release carries a binary of it: it
  builds from source (`make build`, or
  `go run github.com/lolay/passbroker/api/fake/cmd/fakebroker@latest`, from the
  release after v0.1.0, which has it under the root `cmd/`), and the Homebrew
  formula and Scoop manifest install only `passbroker` (Q1).
- **Reachable from a VM.** `--listen 0.0.0.0:8787 --tls` serves HTTPS with a
  certificate naming `localhost`, every address the host listens on (link-local ones
  aside) and any `--tls-name` given, under a CA it makes at each start and writes to
  `<dir>/fake-ca.pem`. The CA's key is never kept, so trusting the file trusts that
  one certificate; both last 30 days. `<dir>` is `--dir`, else `passbroker-fake` in
  the user's cache directory. The file is written last, so a start that fails leaves
  it as it was. It is one fake per `<dir>`: a second that starts replaces the file
  and the first one's clients stop trusting it, so give each its own `--dir`. The
  binary prints the `PASSBROKER_CA_FILE` line with the `PASSBROKER_URL` one, and the
  other addresses it answers as; the URL it prints for `0.0.0.0` is `localhost`, so
  a VM uses one of the others. The CLI in the VM trusts the CA through
  `PASSBROKER_CA_FILE`. That's how a Tart VM (or any runner) on the same
  host reaches a fake running on the host, since the CLI accepts plain `http` only
  on loopback. A tunnel that makes the fake loopback inside the VM (`ssh -R
  8787:127.0.0.1:8787`) works too, with no certificate.
- **No insecure switch in the CLI.** The overrides a fake needs (an approve page
  with no passkey, attestation taken as given, a control API) live in `fakebroker`,
  never as a flag in `passbroker`. The CLI's only knob is which CA to trust: a
  shipped client that can be talked into plain HTTP on a network would carry
  DPoP-bound session tokens and real credentials in the clear.
- **Not in the shipped `passbroker` binary.** A security tool shouldn't carry a fake
  approver; no hidden `dev` subcommand.

Its seams are constructor options: a `Clock` (`FakeClock` for tests), the source of
randomness every id, code and token comes from, and the `TokenSource` that mints. So
tests can freeze time, step it past a grant's end, and get stable ids in golden
output. Only `Passbroker-Request-Id` comes from elsewhere and differs each run, so how
often a client polls changes no other id. State is maps behind one lock, with no
`Store` interface: nothing would ever implement it twice, since persistence isn't
planned.

**Which addresses it answers as.** The binary answers only for the address it was
told to listen on, the one that resolved to, and `localhost`, each with its port, and
gives any other `Host` a `421`. That is what makes a
proof's `htu` mean this broker, and it keeps a web page from reaching the fake through
a DNS name of its own. In-process, with no `Origins` option, it takes the request's own
host, since `httptest` picks the port. Without `--tls`, `--listen` takes a loopback
address only.

## Playing the person

Two people exist unless a test says otherwise: Alex (`alex@example.com`, username
`alex`) in `acme`, who answers when nobody is named, and Sam (`sam@example.com`) in
`globex`. A start that names no providers asks for `gcp` and `github` in `acme`, and
`gcp` in `globex`. An attested start with no hint is pushed to Alex. Someone can't
answer a start for an organization they aren't in: they get an error, and the ask stays
open.

The fake never approves on its own unless told to. Three ways to answer an ask:

1. **The approve page.** `http://127.0.0.1:8787/approve` is a one-page HTML form
   that copies the real web approve flow at its plainest: enter the code (or follow
   `verification_uri_complete`), see the session's name, source and providers, tick
   or untick providers, add others, pick the grant (no more than the session's
   maximum), Approve or Deny. No passkey; a banner says `fake broker: no real
   approval`. This is how to see the whole flow from a terminal and a browser before
   the console exists.
   - There is no sign-in: a picker says who is answering, starting at someone who can.
   - Opening the page changes nothing. The session binds when a button is pressed, so
     that is also when a refusal ends the ask.
   - `ADD` and `EXTEND` asks have no code, so the first page also lists every ask
     pushed to someone, hinted `START`s included. Answered from that list, the person
     picks the number from three, a sample's too, and a wrong one denies the ask. The
     other two are drawn at random with the ask, so a reload offers the same three.
     Only the ask's code, typed or followed, stands in for the number, and a hinted
     `START` reached from the list doesn't show its code.
   - `local_declines` show greyed, with their reason. A sample is labelled "Sample:
     grants nothing".
2. **The control API**, for tests and scripts (loopback only, under `/_fake/`, never
   part of the contract):

   | Route | Does |
   |---|---|
   | `POST /_fake/asks/{ask}:approve` | `{ask}` is the ask id (from `/_fake/state`) or, for a START, its user code; body `{number?, providers?, grantSeconds?, added?, account?}`; `account` plays the person the session binds to; on a pushed ask a wrong `number` denies as the real one would, and none at all means the right one |
   | `POST /_fake/asks/{ask}:deny` | settles `DENIED` |
   | `POST /_fake/sessions/{name}:revoke` | `REVOKED`; sends the `revoked` event. Body `{by?}`: `PERSON`, the default, is the session's person, from the phone; `ADMIN` is an Owner or Admin of the organization who isn't that person, and the event says nothing of where from |
   | `POST /_fake/sessions/{name}/grants/{provider}:revoke` | `REVOKED`, sends a `grant` event |
   | `POST /_fake/refusals` | body `{reason, organization?, account?, provider?}`: refuse from now on as session-v1.md "Refusals" says (`ORG_SUSPENDED`, `ORG_PAUSED`, `MEMBER_SUSPENDED`, or `PAUSED_BY_ORG` with a `provider`); a pause or member suspend also revokes what it covers, with the reason |
   | `DELETE /_fake/refusals` | lifts every refusal (unsuspend, resume) |
   | `POST /_fake/mint-failures` | body `{provider}`: every mint for that provider fails `provider-refused`, as a provider's own session length ending would |
   | `DELETE /_fake/mint-failures` | lets every provider mint again |
   | `POST /_fake/clock:advance` | body `{seconds}`; only with a clock that can be moved (`--fake-clock`), else `404` |
   | `GET /_fake/state` | the broker's time and every session, ask and grant, for assertions; no code or token |

   An ask answers `200` with `{data: Ask, meta: {}}`, which may be `DENIED` (a wrong
   number, a refusal, nothing left to grant). A session or grant revoke answers the
   Session, the clock `{data: {now}}`, the state `{data: {now, sessions}}`, and the
   refusals and mint failures `204`. A body is optional where every member is, and is
   strictly decoded. Errors are `about:blank` problems: `404` no such thing, `409`
   already settled or over, `403` not that person's to answer, `422` invalid.

   **Nothing here has a credential**, so the control API answers loopback callers
   only, whatever `--listen` says. It and the page's form also refuse what a browser
   marks as another origin's (`Sec-Fetch-Site`, else `Origin`), so a web page the
   person has open can't post to the loopback broker; `curl` sends neither header.
   The approve page itself answers anyone who reaches the listener: with `--tls` on a
   network, that includes the machine asking.
3. **Scenarios**, `--scenario` on the binary (repeatable) and `Scenarios` on the
   package. One may say how asks are answered (`manual`, `approve-after`, `partial`,
   `deny`, `expire`) and one how the stream fails (`no-stream`, `drop-stream`); the
   rest add up. Two that contradict stop the fake at start.

   | `--scenario` | Behavior |
   |---|---|
   | `manual` (default) | waits for the page or the control API |
   | `approve-after=3s` | approves every ask as asked, after the delay |
   | `partial` | approves the first provider, declines the rest `REMOVED_BY_PERSON`, adds `azure` when it can be added |
   | `deny` | denies every ask |
   | `expire` | never answers; asks expire at `expires_in` (shorten with `--ask-ttl 20s`) |
   | `slow-down` | answers the first two polls of each `START` `slow_down` |
   | `no-stream` | the events route hangs with no bytes, to force the poll fallback |
   | `drop-stream=30s` | cuts every stream's connection after 30s |
   | `revoke-after=60s` | revokes each session a minute after approval, as from the phone |
   | `no-account` | the page a code leads to shows a fake sign-up step first, which gives the ask `signupAskSeconds` |
   | `refuse=ORG_SUSPENDED` | every org refuses with that reason (also `ORG_PAUSED`, `MEMBER_SUSPENDED`): starts end at binding, operation 5 fails up front |
   | `fail-mint=gcp` | grants it as usual, then every mint for it fails `provider-refused` with a made-up provider error, as a provider's own session length ending would |
   | `pause=github` | that provider is paused: a mixed ask declines it `PAUSED_BY_ORG`; an `ADD` or `EXTEND` for it alone fails `provider-paused` up front, a `START` for it alone ends `DENIED` with it `PAUSED_BY_ORG` once it binds |
   | (any) | a `sample=true` start is approved, denied or expired like any other, and approving it ends it with no grants |

   A scenario that approves answers as the person the ask is bound or pushed to, else
   the first who belongs to the organization it names (Alex when it names none). An
   ask nobody can answer waits until it expires. Delays run on the broker's clock.

## Fake providers and tokens

- The catalog is `gcp`, `github`, `aws`, `azure`, `databricks` and `fake`. `aws` lends
  for at most 12 hours, so a grant can be too long for one provider alone.
- Every provider in the catalog is "connected" for the fake person unless
  `--not-connected databricks` or `--not-allowed aws` says otherwise. A
  `--not-allowed` provider is in the Session's `notAllowed` once approved.
- `mintToken` returns syntactically right, useless values that are easy to spot in
  logs: `ya29.FAKE-<session>-<n>` for Google, `ASIAFAKE...` for AWS,
  `gho_FAKE...` for GitHub. Lifetimes are short (`--token-ttl 2m` default) so
  `serve`'s refresh runs within a demo.
- Grant length follows [session-v1.md](session-v1.md) "Grant length": 30 minutes
  by default, at most 36 hours (`maxGrantSeconds` 129600) whatever the source
  platform, and `grant-too-long` past it. `--max-grant 12h`
  sets a lower maximum for every session, to play an Enterprise policy; nothing
  raises it past 36 hours. Tests step past a 36-hour grant with the fake clock.
- Operation 12 (`/session/v1/config`) serves the same fields as the hosted broker
  with today's defaults; `--ask-ttl` and `--max-grant` set `askSeconds` and
  `maxGrantSeconds`, and `--config <field>=<seconds>` sets any other, so tests can
  shorten fail-closed or send an out-of-range value to check the CLI refuses it. The
  fake follows its own config, except that no grant passes 36 hours whatever it says.
  `--token-ttl` isn't in the config: it is how long a provider's token lasts.
  `--config` checks a field's name and not its value, and can't set what `--ask-ttl`
  or `--max-grant` already did.
- `--fake-clock` starts the clock at the present and stops it there: time moves only
  by `POST /_fake/clock:advance`. A client then has to take a proof's `iat` from the
  broker (`/_fake/state`), so it is for scripted tests, not for a CLI on wall time.
- It serves the contract's own docs like any broker (session-v1.md "HTTP binding"):
  `/session/v1/openapi.json`, `/session/v1/docs` and the `/session/v1` index.
- It plays both sides of the version check (session-v1.md "Versioning and
  compatibility"): it answers with `Passbroker-Contract` from the `compat.yaml` it
  was built with, and refuses a CLI under its `minimumCli` with `400 cli-too-old`.
  `--minimum-cli 9.0.0` overrides the floor, so tests can see the CLI's message for
  the refusal, and `--contract` the version it says it speaks, which a CLI names
  under a failed call's error when it's a lower minor than its own. A `dev` CLI is
  never too old (session-v1.md).
- It asks for a server nonce in each proof only when told to (the `RequireNonce`
  option), so a test can check that the CLI sends one. The nonce changes every 5
  minutes, and the one before still works.
- Tokens rotate as little as they can: a refresh gives a new access token and keeps the
  refresh token, so an answer lost on the way doesn't cost the machine its session.
- The `fake` provider (`passbroker start fake`) delivers through a token file at a
  path the test picks, so the adapter pipeline can be tested end to end with no
  provider CLI installed.

## Real tokens for chosen providers

By default every token is fake. For a real end-to-end run before the hosted broker
exists, the fake can mint **real** tokens for the providers named, from credentials
already on the machine it runs on (decided 2026-12-21):

| `--provider-source` | Mints with |
|---|---|
| `gcp=gcloud:<account>` | `gcloud auth print-access-token --account <account>` |
| `github=gh:<host>` | `gh auth token --hostname <host>` |
| `aws=profile:<name>` | `aws configure export-credentials --profile <name> --format process` |
| `<provider>=file:<path>` | a token file someone else keeps fresh |

The typical run: the fake on a Mac with `--tls --provider-source
gcp=gcloud:you@example.com`, a Tart VM running a self-hosted Claude Code runner with
the CLI pointed at it, an approval on the fake's `/approve` page, then `gcloud storage
ls` in the VM acting as you, a revocation from the control API clearing the VM's token file.
Everything except the hosted broker and the phone is real.

Guard rails: real sources need `--tls` or a loopback listener, refuse to start
without `--i-know-this-mints-real-tokens` (decided 2026-12-21; a fake that hands out real
credentials should never start by accident), and log every mint with the provider and
session. The fake never stores the host's credentials; it shells out per mint.

## What it must get right

The fake is only worth having if the CLI can't tell it from the real broker on any
path the CLI takes. So: it passes the same `api/conformance/` suite the commercial
broker runs (DPoP binding, device-code errors, one open ask, `304` polling, SSE
snapshot and heartbeat, problem types); it validates requests strictly; and a
behavior the real broker adds later lands in the conformance suite first, then the
fake, then the commercial repo picks up the release.

What it doesn't do: real OAuth to providers, real passkeys, persistence across
restarts (`--state file.json` is a later nicety, not planned), attestation
verification beyond "present and well-formed" (`--reject-attestation` makes it
fail, to test the CLI's message). It believes none of an attestation's claims, so it
neither checks `source` against them nor ends a grant with them. Nor does it
rate-limit (no `429`), or fail a provider's own prompt (`PROMPT_DENIED`,
`CONSENT_EXPIRED`).

## Open questions

- **Q1. Ship `fakebroker` in releases?** (a) No, `go install` only: its users are
  CI and broker authors, who have Go. (b) Yes, as a separate archive, for machines
  without Go. Answered: (a), 2026-12-25.
- **Q2. Where does the fake's package live once the CLI's tests need it?** It is in
  `api/internal/`, which only `api/` can import: its exported API uses the types in
  the root `internal/`, so it isn't made public. (a) Move it to the root
  `internal/`, where code two components share goes; the CLI's tests run it
  in-process. (b) Leave it, and the CLI's tests run the binary. Open; needed before
  roadmap m4.
