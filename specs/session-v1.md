# session/v1: the public session contract

Status: approved 2026-12-24 (the Owner's review). Owner: not needed. The document
([`api/contract/session-v1.yaml`](../api/contract/session-v1.yaml)), its Go types,
`compat.yaml`, a fake broker that serves every operation and the conformance suite
in `api/conformance/` are built.

The one contract the open CLI speaks to a broker: start a session, wait for the
person's answer, mint provider tokens inside the grant, ask for more, end. The
private hosted broker, the fake broker in this repo
([fake-broker.md](fake-broker.md)) and any self-hosted broker implement it, and
the conformance suite in this repo proves each one does.

Nothing person-scoped is here (listing sessions, revoking, approving). That's the
hosted broker's private API. A session
credential can only ever see and change its own session.

Sources: the product's architecture and CLI design notes and their decision log
(through 2026-12-09). Where this spec decided something the notes left open, it
gives the date: the Owner confirmed five contract calls on 2026-12-16 (Q3 to Q7)
and approved the rest with this spec on 2026-12-21.

## Wire binding: REST and OpenAPI, not Connect

**Plain HTTP + JSON described by OpenAPI 3.1, with server-sent events for the
watch stream** (Q1, answered 2026-12-09). This reverses the design notes' 2026-12-02
"Connect for every client" decision.

Why:

- **The house API rules are REST-shaped.** RFC 9457 problems, the `{data, meta}`
  envelope, `Idempotency-Key` with `303` replays, strict decoding to `422`, `ETag`
  and `If-Match`, `/vN` in the path, an OpenAPI document for every public API
  (lolay's API design rules). Connect meets none of them without a labeled
  departure on each: its errors are gRPC codes, every call is a `POST`, and there's
  no envelope.
- **lolay's other APIs are REST** (RFC 9457, `{data, meta}`, custom verbs). One shape
  should hold across lolay's products, the wire format included.
- **The public contract is small and public.** Twelve operations. A security reviewer,
  a self-hosted broker author or `curl` reads REST without a toolchain. The
  binary-protobuf payoff is nil at this size.
- **The proxy reason for leaving gRPC holds for REST too.** It's HTTP/1.1, no
  trailers. The one stream becomes SSE (`text/event-stream`), which is plain
  HTTP/1.1 and has the same buffering risk as any long-lived response through an
  agent platform's proxy; the 15-second poll fallback covers both.
- **Two of the three key flows are already RFCs.** Starting is the OAuth device
  authorization grant (RFC 8628) and the VM-key binding is DPoP (RFC 9449). Both
  are form-encoded OAuth endpoints, which Connect would have to wrap or sit beside
  anyway.

What it costs: the four clients (Go CLI, TypeScript console, Swift, Kotlin) lose
one `buf generate`. OpenAPI generators cover it unevenly: `oapi-codegen` (Go
types), `openapi-typescript` (console), Apple's `swift-openapi-generator` (Apple
apps); Kotlin is hand-written or `openapi-generator`. Breaking checks move from
`buf breaking` to `oasdiff breaking`. The private contracts in the commercial repo
follow the same choice, so the decision covers them too. The appendix keeps the
Connect mapping that was not taken, for the record.

## Model

```mermaid
stateDiagram-v2
    [*] --> PENDING: device authorization (start)
    PENDING --> ACTIVE: person approves (≥1 provider granted)
    PENDING --> DENIED: denied, nothing approved, refused, or wrong number
    PENDING --> ENDED: a sample approved, or the CLI cancelled the start
    PENDING --> EXPIRED: not answered in time (config askSeconds, signupAskSeconds)
    ACTIVE --> ACTIVE: add / extend approved, a grant revoked, token minted
    ACTIVE --> ENDED: end (CLI), or the last grant's expiresAt passed
    ACTIVE --> REVOKED: revoke from phone, console or MCP, member suspend, org pause
    DENIED --> [*]
    EXPIRED --> [*]
    ENDED --> [*]
    REVOKED --> [*]
```

**Session**: one agent session on one machine, approved by one person, in one
organization. Fields: `id` (UUIDv4), `name` (`brave-otter`, proposed by the CLI,
confirmed by the broker), `state` (`PENDING`, `ACTIVE`, `ENDED`, `REVOKED`,
`DENIED`, `EXPIRED`), `organization` (`{slug, name}`), `approver` (`{accountId,
email, displayName}`, set once approved), `source` (below), `attested` (bool),
`sample` (bool), `maxGrantSeconds` (the longest grant this session can ask for,
"Grant length" below; set once approved), `createdAt`, `endedAt`, `clearedAt` (when `serve` confirmed it cleared every hook after a revoke, operation 11; empty until then), `grants[]`, `requestable[]`, `notAllowed[]`, `revokedReason` and `helpUrl` (when an organization action revoked the session), `webUrl`
(`https://app.passbroker.io/acme/sessions/brave-otter`).

**Source**: what the CLI detected: `platform` (`CLAUDE`, `CODEX`, `CURSOR`,
`COPILOT`, `GITHUB_ACTIONS`, `LOCAL`, `OTHER`), `repository` (`lolay/agent-images`
or empty), `ref` (the checked-out branch or tag, `claude/fix-login`, or
empty when detached), `commit` (the full `HEAD` SHA, or empty), `host` (hostname),
`os`, `arch`, `cliVersion`. All of these are what the machine reports; an approval
screen marks them so, except where the attestation proves them (a GitHub Actions
OIDC token carries `repository`, `ref` and `sha`, and the broker rejects a start
whose reported values disagree with it). The broker adds the caller IP and rough
location for the approval screen; the CLI never sends them. `ref` and `commit` were
added 2026-12-10 so a person can recognise their own session on a cloud runner,
where the branch is often the quickest tell.

**Grant**: one provider on one session: `provider` (`gcp`), `state` (`GRANTED`,
`REVOKED`, `LAPSED`), `origin` (`ASKED` or `ADDED_BY_PERSON`, the CLI's `added`),
`identity` (the provider account the grant acts as, `alex@example.com`, display only: a person may hold several connections to one provider and the approval picks one; added 2026-12-10), `connectionKind` (`OAUTH` or `API_TOKEN`; an API-token grant hands the session the
token itself, and the CLI says so), `expiresAt`, `revokedReason`, `helpUrl` (with `revokedReason`), `clearedAt` (when `serve` confirmed it cleared this provider's hooks after a revoke, operation 11; empty until then). `grants[]` holds at most one grant per provider. A person can remove a revoked or lapsed grant from the session, and it then drops out of `grants[]`, so a later add can grant that provider again, from the same connection or another. An `ADD` ask for a provider whose grant is revoked or lapsed is allowed too: approving it replaces that grant (added 2026-12-10).

**Ask**: one pending question to the person: the first one on start, and one per
`add` or `extend`. Fields: `id`, `kind` (`START`, `ADD`, `EXTEND`), `state`
(`PENDING`, `APPROVED`, `DENIED`, `EXPIRED`, `CANCELLED`), `providers[]` (each
`{provider, grantSeconds}`), `number` (two digits, `"42"`, on every ADD and EXTEND ask, and on a START ask
that carried a `login_hint` or an attestation; empty on a START ask without one), `userCode`
(`K7QX-9P2M`), `verificationUri`, `verificationUriComplete`, `expiresAt`,
`results[]` once settled, `endReason` and `helpUrl` when the ask ended for a reason
the CLI must report ("Refusals", below). **The ask is a proposal**: the person can untick
providers, add others they've connected, and shorten the grant, so `results[]`
can differ from what was asked.

**Result** (per provider, once an ask settles): `provider`, `result`
(`GRANTED`, `ADDED`, `DECLINED`, `FAILED`), `reason` (`REMOVED_BY_PERSON`,
`NOT_CONNECTED`, `NOT_ALLOWED_BY_ORG`, `PAUSED_BY_ORG`, `PROMPT_DENIED`,
`CONSENT_EXPIRED`, `PROVIDER_REFUSED`), `expiresAt`, `helpUrl` (set with
`PAUSED_BY_ORG`), `next` (a human hint the CLI prints:
`connect at app.passbroker.io/acme/connections, then run passbroker add databricks`).
`PLATFORM_PROVIDED` is the CLI's own result and never comes from the broker.

**Requestable**: the providers the approver has connected and the org allows,
by id only, so `status` can say what `add` could get. Empty before approval.

**Not allowed**: `notAllowed`, the providers the org doesn't allow, by id only,
connected or not, so `status` can say `add` won't get them (Q14). Empty before
approval, and when the org allows every provider.

**Grant length** (decided 2026-12-21). A grant is how long the session can keep
minting, not the life of any one token. It defaults to the broker's
`defaultGrantSeconds` (1800, 30 minutes, today) and can be asked for up to 129600
(36 hours) on Free and Pro, so one long
unattended run is covered up front; past that it takes an `EXTEND`. On Enterprise
the organization's policy sets the maximum. A `LOCAL` session gets the same
maximum as an agent session. The broker returns the
effective maximum as the Session's `maxGrantSeconds`; a provider's catalog
`maxGrantSeconds` (operation 10) can be lower, and then the lower one applies to
that provider. The person can shorten a grant in the approval, never lengthen it
past the maximum.

A provider's own session length can end access sooner whatever the grant says:
Google Cloud session control (at most 24 hours, unless the Workspace admin exempts
the app) and IAM Identity Center's session duration (8 hours by default) both do.
The grant stays `GRANTED`; minting fails with `provider-refused` (operation 8),
which carries the provider's own error, and the CLI reports it as the provider's,
not as a Passbroker refusal.

**The code to type, the number to tap** (decided 2026-12-09). A START ask reaches a
person in one of two ways:

- *Code*: the person enters `userCode` (typed, scanned from the QR, or by following
  `verificationUriComplete`, a short universal link
  `https://app.passbroker.io/a/K7QX9P2M`), which binds the session to the account
  they're signed into. Having the code proves they saw this session's output.
- *Push*: the CLI sent a `login_hint` (an email or username, usually
  `PASSBROKER_ACCOUNT` in the runner's environment) or an attestation that names
  the person, so the broker pushes the ask to that account's devices. The hint is
  **untrusted**: anyone can name anyone. The push carries the ask's `number`, the
  CLI prints the same number, and the person picks it from three; only the right
  pick binds the session.

`ADD` and `EXTEND` asks go to the person the session is already bound to, as a push
with a fresh `number` the CLI prints. **Every push carries a number, every time**:
three number buttons are what make a push safe to answer from the notification or
the Live Activity without opening the app (a wrong pick ends the ask for good, as
`DENIED` with `endReason: NUMBER_MISMATCH`, and flags it), where a
"confirm the code" button would be tapped without looking. On every path the approval screen leads with where the
session runs (platform, repo, IP and rough location, attestation; not the hostname, which is random on cloud runners), which is
the defense against someone forwarding their own code to a victim.

**Hinted pushes are rate-limited and quiet**, so naming someone else's account can't
flood them (decided 2026-12-21): per target account at most 3 open hinted asks and 10 an
hour, plus limits per source IP and per hint string; beyond one notification per
window they collect silently in the app's requests list; the person can set requests
by email to anyone, attested sessions only, or off (code only), and block a source.
The device authorization response is the same whether or not the hinted account
exists, so the hint can't enumerate accounts.

**Asks live `askSeconds`** (300, 5 minutes, today; decided 2026-12-09, made server
config 2026-12-24): the code, its link and QR, and any pushed number die together.
One exception: once a code has been entered by someone signing up, that ask gets up
to `signupAskSeconds` (900 today) to finish sign-up and approve. The CLI
never expires an ask on its own clock: it polls until the token endpoint answers
`expired_token`, and while a sign-up is under way `authorization_pending` carries an
`expires_in` member with the time left, which the CLI's countdown follows (decided
2026-12-16, Q6). A dead code means running `start` again.

The per-target-account limit on hinted pushes resets whenever the person approves
one of them: approving proves they want the pushes.

**Refusals** (decided 2026-12-10). Some asks can't succeed however often they are
made, and the CLI must say so once and stop, so an agent doesn't keep trying other
ways. An ask that can't succeed ends at once as `DENIED` with an `endReason`, and a
call that can be refused up front fails at once with a problem ("Errors"). The
reasons are a closed list:

| Reason | Means | Problem slug |
|---|---|---|
| `ORG_SUSPENDED` | The organization is suspended; its owners can restore it | `org-suspended` |
| `ORG_PAUSED` | The organization has paused all access, for every provider | `org-paused` |
| `MEMBER_SUSPENDED` | The approver's membership in this organization is suspended | `member-suspended` |
| `PAUSED_BY_ORG` | Per provider, in `results[]`: the organization paused this provider; the rest of the ask can still be approved | `provider-paused` |

The first three are refusals: the broker won't accept new asks in that organization
for that reason, and retrying won't help until a person there changes it. `helpUrl`
is the matching problem `type` URI, which dereferences to a public help page for
that reason. `NUMBER_MISMATCH` is an `endReason` too (a wrong number was picked on a
push; `helpUrl` names `number-mismatch`), but it isn't a refusal: the ask is dead,
and a new `start` with the person watching can succeed.

When each applies: an `ADD` or `EXTEND` ask on a bound session is refused up front
(operation 5 fails with the refusal's problem, on a session that refusal has
revoked too; other calls that act on a revoked session answer `session-over`). A `START` ask is refused when it binds, not before: the device
authorization answers the same for every `organization` and `login_hint`, so an
unauthenticated caller learns nothing about an org or an account; once the person
enters the code (or the session binds by attestation) in a refused org, the ask ends
at once and polling returns `access_denied` with the reason. A pushed hint for a
suspended member sends no push. A revoke caused by a member suspend or an org pause
carries the reason too (operation 4's `revoked` event), and a provider pause revokes
that grant with `revokedReason: PAUSED_BY_ORG`. Operation 3 carries the same reason
and `helpUrl`, so a CLI whose stream is down still learns why (Q15).

Codes: `number` is 10 to 99, fresh per ask, never repeated among one person's open
asks. `userCode`
is eight characters of Crockford base32 without vowels, shown `XXXX-XXXX`, per
RFC 8628 §6.1's guidance (decided 2026-12-21).

## Session credential

- An OAuth access token (opaque, `accessTokenSeconds`, 600 today) and a refresh token, both
  **DPoP-bound (RFC 9449) to a key pair the CLI makes on the VM** (ES256; the
  private key never leaves the CLI's config directory). Refreshing needs a DPoP
  proof from the same key, which is "refreshable only by the holder of the VM's
  key" from the architecture, by an RFC (decided 2026-12-21).
- Scope: this session only. The refresh token works while the session is `ACTIVE`
  and stops when it leaves it. A session stays `ACTIVE` until its last grant's
  `expiresAt`, even when every grant has been revoked one by one (a provider
  removed or paused), so the person can add a provider back to the same session;
  it ends then, or at `end` or a session revoke (decided 2026-12-16, Q5). Minting still needs
  a live grant.
- Every `/session/v1` call except the catalog, the config and the docs routes sends
  `Authorization: DPoP <token>` and a `DPoP` proof header; polling, refresh and the
  device-code revoke send the proof alone. Until the START ask
  settles the CLI holds only the device code, which `dpop_jkt` binds to its key;
  `session.json` keeps it so any command can carry on (cli.md "`serve`").
- An attested session sends the platform's token once, at start
  (`attestation` parameter, below). The grant never outlives it.

## Operations

| # | Operation | Called by | Auth |
|---|---|---|---|
| 1 | Device authorization (start) | `start` | none, or attestation |
| 2 | Token (poll for approval, refresh) | `serve` (for `start` and `status --wait`), `try` | device code, or DPoP refresh |
| 3 | Get session | `status`, `serve` poll fallback | DPoP |
| 4 | Watch session (SSE) | `serve` | DPoP |
| 5 | Create ask (add, extend) | `add`, `extend` | DPoP |
| 6 | Get ask | `add`, `extend`, `status --wait` | DPoP |
| 7 | Cancel ask | Ctrl-C (a hosted connector cancels through the hosted API instead) | DPoP, or the device code for a START |
| 8 | Mint provider token | `token`, `serve` | DPoP |
| 9 | End session | `end` | DPoP |
| 10 | Provider catalog | `doctor`, `status` | none |
| 11 | Confirm cleared | `serve` | DPoP |
| 12 | Broker config | `serve` at startup, as it expires and on `config --refresh`; a command only when no `serve` is running | none |

## HTTP binding

Base URL: `https://api.passbroker.io` (dev `https://api.passbroker.dev`; fake
`http://127.0.0.1:8787`). The CLI reads it from `PASSBROKER_URL` and accepts plain
`http` only for loopback hosts; anything else is HTTPS, with `PASSBROKER_CA_FILE`
for a self-signed broker (the fake on a host machine, reached from a VM).

Contract paths are `/session/v1/...` (decided 2026-12-21: several contracts share one
host, so the contract's name leads, then its integer major, the way a proto
package reads). OAuth endpoints sit at `/oauth/...` and are discovered from
`/.well-known/oauth-authorization-server` (RFC 8414); their bodies follow RFC 6749
and RFC 8628, not the envelope.

The broker serves this contract's own docs, with no auth (decided 2026-12-24):
`GET /session/v1/openapi.json` is the OpenAPI document as the broker implements it,
`GET /session/v1/docs` a page that renders it, and `GET /session/v1` redirects a
browser to that page and gives anything else a small JSON index (`openapi`, `docs`,
the OAuth metadata URL). The fake broker serves all three.

### 1. `POST /oauth/device_authorization` (RFC 8628 §3.1)

Form body:

| Parameter | |
|---|---|
| `client_id` | `passbroker-cli` |
| `scope` | `session` |
| `providers` | space-separated `gcp github`, or empty to use the org's defaults |
| `grant_seconds` | requested grant; omitted, the broker's `defaultGrantSeconds`; past the config's `maxGrantSeconds`, `400` `invalid_request`. Once the session binds, the approval offers no more than the session's `maxGrantSeconds`, and the granted `expiresAt` says what was given |
| `session_name` | the CLI's proposal |
| `source` | the Source object as compact JSON |
| `organization` | org slug, if `--org` or `.passbroker.yaml` set one |
| `login_hint` | who should approve, so the broker can push to that person's devices: a sign-in email, a username, or an account id (OIDC's `login_hint` semantics; the CLI sends the account id it kept from the last approval; decided 2026-12-16, Q7), untrusted. The CLI fills it from `--account`, `PASSBROKER_ACCOUNT`, or the account this config directory last approved with. With none, the person starts from the code. Rate limits above |
| `local_declines` | JSON list of `{provider, reason}` the CLI already declined on this machine (another person signed in), so the approval screen shows them greyed with the reason |
| `sample` | `true` for `passbroker try`: a sample approval that grants nothing. `providers` must be empty (`400` `invalid_request` otherwise). The approval screens label it "Sample: grants nothing"; approving ends the session with no grants. Rate-limited like hinted pushes; kept out of the session lists and audit as a session (added 2026-12-10) |
| `dpop_jkt` | RFC 9449 §10 thumbprint of the VM key, so only this key can redeem the device code |
| `attestation`, `attestation_type` | optional: a Claude Code session JWT (`claude`) or a GitHub Actions OIDC token (`github-oidc`) |

Response `200` (RFC 8628 §3.2 plus extension members, which RFC 8628 allows):
`device_code`, `user_code`, `verification_uri`, `verification_uri_complete`,
`expires_in` (`askSeconds`), `interval` (`pollIntervalSeconds`), and `number` (set whenever the request carried
a `login_hint` or an attestation, whether or not a push goes out, so the response
can't tell whether the hinted account exists, is suspended or takes pushes; empty
otherwise; decided 2026-12-16, Q4), `session_id`, `session_name`.
The approver's `accountId` (on the token response's `session.approver`) is what the CLI keeps as the next `login_hint`. No account yet is not an error: `verification_uri_complete` lands on sign-up, which
continues into the approval.

### 2. `POST /oauth/token`

- **Polling** (RFC 8628 §3.4): `grant_type=urn:ietf:params:oauth:grant-type:device_code`,
  `device_code`, `client_id`, with a `DPoP` proof. Errors per §3.5:
  `authorization_pending`, `slow_down`, `access_denied` (denied or nothing granted;
  the body's `results` member carries the per-provider block, and `end_reason` and
  `help_url` members carry a refusal or a number mismatch; a refusal also carries
  `organization`, "Refusals"), `expired_token`.
  Success: `access_token`, `token_type: DPoP`, `expires_in`, `refresh_token`, a
  `session` member with the Session, and `results`: a Result for every provider
  asked for, plus any the person added, so the CLI can say what was declined and why
  (cli.md F1; Q12). For a sample, success carries the `session` member already
  `ENDED` with `sample: true` and no grants, empty `results`, an `access_token` that
  every call refuses as `session-over`, and no `refresh_token`; the CLI reports
  success and discards it.
- **Refresh**: `grant_type=refresh_token`, with a `DPoP` proof by the same key.
  `invalid_grant` once the session is over; the CLI treats that as revoked. When an
  organization action revoked it, the body also has `end_reason` and `help_url`, so
  a CLI whose stream was down and whose access token had expired still learns why
  (Q15).

### 3. `GET /session/v1/session`

The caller's own session (a singleton: the credential names it). `200` with
`{data: Session, meta: {}}`, `ETag`. The poll fallback sends `If-None-Match` and
gets `304` when nothing changed.

While the access token lasts, a revoked or ended session still answers this call
`200` with its `state`; calls that act on the session answer `403` `session-over`
(operation 5 excepted, on a session a still-standing refusal revoked: "Refusals").
It says why access stopped, as the stream does (Q15). A grant an organization action
revoked has `revokedReason` and `helpUrl`. A session an organization action revoked
has the `revoked` event's `reason` as `revokedReason`, and its `helpUrl`: on the
Session, and on the `session-over` problem when a call answers that instead. A
revoke by the person or an admin has neither.

### 4. `GET /session/v1/session/events`

`text/event-stream`. Events, each `data:` a JSON object with `type` and the changed
resource:

| `event:` | When | `serve` does |
|---|---|---|
| `session` | any session field changed (also sent first, as a snapshot) | update local state |
| `grant` | a grant was revoked, lapsed or extended | revoke clears that provider's hooks, then confirms (operation 11) |
| `ask` | an ask settled | wakes a waiting `add`/`extend`/`status --wait` |
| `revoked` | the session was revoked (reason; by the person or an admin; from which client, if the person; `reason` is `MEMBER_SUSPENDED` or `ORG_PAUSED`, with `helpUrl`, when an org action caused it) | clear every hook, confirm (operation 11), print, exit |

A `: heartbeat` comment every `heartbeatSeconds` (15 today). The client resumes
with `Last-Event-ID`. If no byte arrives for `staleSeconds` (45), or the stream
can't connect, `serve` falls back to operation 3 every `fallbackPollSeconds` (15);
after `failClosedSeconds` (120) with neither it fails closed (clears every hook)
until one comes back. All four come from operation 12.

### 5. `POST /session/v1/session/asks`

Body `{kind: "ADD" | "EXTEND", providers: [{provider, grantSeconds}]}`; for
`EXTEND`, an empty list means every granted provider, each for
`defaultGrantSeconds`, since an empty list carries no length ("Grant length"), so a
client that wants another length names the providers. `ADD` names at least one.
`Idempotency-Key` required.
A `grantSeconds` past the session's `maxGrantSeconds`, or the provider's, fails
with `422` `grant-too-long` naming the maximum.
`201`, `Location`, `{data: Ask}` with a fresh `number`, pushed to the bound
person. One open ask
per session: a second gets `409` `problems/ask-pending` naming the open one. A
refused organization or member fails at once with `403` `org-suspended`,
`org-paused` or `member-suspended`; an ask whose every provider is paused fails with
`403` `provider-paused`, while a mixed one goes out and the paused providers come
back `DECLINED` with `PAUSED_BY_ORG`.

### 6. `GET /session/v1/session/asks/{askId}`

`{data: Ask}`. `?waitSeconds=N` (at most the config's `maxWaitSeconds`, 30 today) long-polls until the state changes or
the wait ends (decided 2026-12-21: lets `status --wait` work where SSE doesn't, with one
call per 30 seconds instead of one per 5).

### 7. `POST /session/v1/session/asks/{askId}:cancel`

Sets `CANCELLED`; the phone drops the prompt. A settled ask returns `200` with its
state unchanged (a set-state transition, so no idempotency key).

A START ask has no access token behind it yet, so it is cancelled by revoking its
device code (RFC 7009): `POST /oauth/revoke` with `token=<device_code>`,
`token_type_hint=device_code` and a `DPoP` proof by the bound key. The ask becomes
`CANCELLED`, the session `ENDED`, and polling answers `expired_token` (decided
2026-12-16, Q3).

### 8. `POST /session/v1/session/grants/{provider}:mintToken`

Returns a token in the provider's shape, from the person's stored connection:

```json
{"data": {"provider": "gcp", "kind": "OAUTH2_ACCESS_TOKEN",
  "accessToken": "ya29...", "expiresAt": "2026-12-09T14:32:00.000000Z",
  "renewAfter": "2026-12-09T14:22:00.000000Z"}, "meta": {}}
```

Kinds: `OAUTH2_ACCESS_TOKEN` (gcp, github, azure, databricks), `AWS_CREDENTIALS`
(`accessKeyId`, `secretAccessKey`, `sessionToken`), `API_TOKEN` (`token`, no expiry).
`renewAfter` is when `serve` should mint again (80% of the token's life). No
`Idempotency-Key`: a second mint is a second short-lived token, which is harmless,
and requiring one would make every hook call carry state (a labeled exemption from
the "every POST" rule). `403` `problems/grant-not-active` once revoked or lapsed, with the grant's
`revokedReason` and, for a refusal reason, its `helpUrl`. `502` `problems/provider-refused`
when the provider won't issue a token for a grant that is still `GRANTED` (its own
session length ended, say, "Grant length"): `detail` carries the provider's error,
and the grant stays as it is.

### 9. `POST /session/v1/session:end`

Sets `ENDED` and revokes every grant at the provider where it can. Idempotent by
construction: an ended session answers `200` again; a revoked one answers `200` with
`state: REVOKED`. Accepts an expired access token as long as the DPoP proof matches
the session key (decided 2026-12-21: `end` must work after a crash and an hour of sleep).

### 10. `GET /session/v1/providers`

Public catalog: `id`, `displayName`, `deliveries` (`TOKEN_FILE`, `CREDENTIAL_PROCESS`,
`GIT_CREDENTIAL_HELPER`, `METADATA_EMULATOR`, `KUBE_EXEC`, `ENV`), `maxGrantSeconds`
(the longest grant for that provider on Free and Pro, at most 129600; the session's
own maximum is the Session's `maxGrantSeconds`), `docsUrl`. `Cache-Control: public, max-age=3600`.

### 11. `POST /session/v1/session:confirmCleared`

Body `{providers: ["gcp"]}`, or an empty list for the whole session after a
`revoked` event. `serve` sends it once it has cleared the hooks, so the person's
screen can move from Revoking to Revoked (decided 2026-12-10: a revoke on the
broker is immediate, but the person wants to see the machine let go). Sets
`clearedAt` on each named grant, or on the session and every grant. Idempotent by
construction: a second call leaves the first time in place. Accepts a revoked
session's access token, even an expired one, as long as the DPoP proof matches the
session key, as `end` does. In any other state an expired token is `401`, and while
the session is `ACTIVE` `serve` refreshes first. `409` `problems/grant-not-revoked`
for a provider whose grant is still `GRANTED`. If no confirmation comes (the machine is gone, or `serve`
can't reach the broker), nothing here changes: `serve`'s own fail-closed rule has
cleared the hooks within two minutes of losing the broker, and the person's side
shows the revoke as not confirmed.

### 12. `GET /session/v1/config`

The broker's timings and limits, so none of them is compiled into a CLI and each
can change without a release (decided by the Owner 2026-12-24, Q11). No auth, since
`start` needs it before there's a session. `{data: Config}`, every value whole
seconds, with today's defaults:

| Field | Today | What it sets |
|---|---|---|
| `askSeconds` | 300 | how long an ask and its code live |
| `signupAskSeconds` | 900 | an ask's life once its code starts a sign-up |
| `pollIntervalSeconds` | 5 | operation 2's polling interval |
| `defaultGrantSeconds` | 1800 | the grant when the CLI names none |
| `maxGrantSeconds` | 129600 | the longest grant any session on this broker can get; a session's own `maxGrantSeconds` is at most this |
| `accessTokenSeconds` | 600 | the session's access token |
| `heartbeatSeconds`, `staleSeconds`, `fallbackPollSeconds`, `failClosedSeconds` | 15, 45, 15, 120 | operation 4's stream and `serve`'s fail-closed rule |
| `maxWaitSeconds` | 30 | operation 6's longest `waitSeconds` |

`Cache-Control: max-age` says how long a copy holds; this is also the first call any
command makes, so `cli-too-old` surfaces here. A value carried
by a more specific response wins over the config's: an ask's `expires_in` or
`expiresAt`, `slow_down`, the token response's `expires_in`, the Session's
`maxGrantSeconds`.

**Held in memory, in native types.** The CLI parses the response once into its own
types (Go `time.Duration`, never strings or raw numbers passed around), checks each
against a sanity range compiled into the CLI (a missing or out-of-range value fails
the call, exit `1`, so a broken broker can't switch off fail-closed), and keeps it
in the process's memory only: never in the config directory, an environment
variable, a flag or a file, so an agent or another process on the machine can't
change it. `serve`, the resident process, holds the session's copy: it refetches
when its copy expires, keeps the last good one if that fails, and answers the other
commands over its socket, so they don't call the broker for it (cli.md "`serve`"). The fake broker serves its own, set by its flags.

### Wire details

What the sections above leave open, settled when the OpenAPI document was written
(2026-12-24). The document has every member's type; these are the choices in it.

**Members and values**

- Every `/session/v1` success is `{data, meta}`, both always present and `meta`
  `{}` today: the docs index and operations 7, 9, 10 (`data` is the list) and 11
  included. The OpenAPI document, its page, the event stream and the OAuth
  endpoints aren't enveloped. Operations 7 and 11 answer `200` with the Ask and the
  Session.
- A member that doesn't apply yet, or at all, is left out: `endedAt`, `clearedAt`,
  `organization` (until the session is bound), `approver` and `maxGrantSeconds`
  (until approved), `revokedReason`, `endReason`, `helpUrl`, a result's `reason`
  (`GRANTED`, `ADDED`) and `expiresAt` (nothing granted), and `userCode` and the
  verification URIs on an `ADD` or `EXTEND` ask. A string this spec calls empty is
  `""` (`number`, `repository`, `ref`, `commit`), and a list with nothing in it is
  `[]` (`grants`, `requestable`, `notAllowed`, an ask's `results` until it settles).
- `access_denied` carries `organization` (`{slug, name}`) only with an `end_reason`
  of `ORG_SUSPENDED`, `ORG_PAUSED` or `MEMBER_SUSPENDED`, and only once the session
  is bound (the person entered the code, or an attestation bound it) by someone who
  belongs to that organization, so the CLI can name it (cli.md F8). A START that
  names an organization the person isn't in is never refused with that
  organization's status. It is never sent on a plain denial, an expiry or a number
  mismatch, nor for an `organization` or `login_hint` the request only named; the
  device authorization answers the same for every organization and hint (Q13).
- A grant's `revokedReason` is set only when an organization action revoked it
  (`PAUSED_BY_ORG`, `ORG_PAUSED`, `MEMBER_SUSPENDED`), and the Session's only when
  one revoked the session (`ORG_PAUSED`, `MEMBER_SUSPENDED`). Each comes with its
  `helpUrl`.
- `session_name` is 1 to 48 lower-case letters, digits and inner hyphens. Ask ids
  and `Passbroker-Request-Id` are UUIDv4, and a problem's `instance` is
  `urn:uuid:<request id>`. Timestamps are RFC 3339 in UTC with `Z`.
  `Passbroker-Contract` is `MAJOR.MINOR.PATCH`. Both headers are on every response.

- Every settled ask has one result per provider asked for. When the ask's own
  `state` or `endReason` says why nothing was granted (expired, cancelled, refused,
  a wrong number), each is `DECLINED` with no `reason`. A person's Deny is
  `REMOVED_BY_PERSON` on each. A `START` that named no providers was asking for the
  organization's defaults, which its `providers` and results list once it binds.

**Proofs** (RFC 9449, settled when the fake broker was written, 2026-12-24)

- One `DPoP` header, `ES256` only, with `jti`, `htm`, `htu` and `iat`, and `ath` on
  every call that sends an access token. `htu` is the URI the client called, by an
  address the broker answers as: a broker never takes the request's `Host` as proof
  of its own name.
- `iat` is within 60 seconds of the broker's clock, either way: the skew `doctor`
  checks. A `jti` works once per key, on any route, for as long as its `iat` would.
- A broker may ask for its own nonce (RFC 9449 §8 and §9), so a CLI has to be able
  to send one. It answers `400` `use_dpop_nonce` on an OAuth endpoint, or `401`
  `about:blank` with `error="use_dpop_nonce"` in `WWW-Authenticate`, and the nonce in
  `DPoP-Nonce`; the CLI repeats the call with that nonce in a new proof. This is the
  one error the CLI tells by a header and not by `type`. Any answer to a call with a
  proof may carry the next nonce.
- A good proof by another key is `invalid_dpop_proof` on an OAuth endpoint, never
  `invalid_grant`, which the CLI reads as a session that is over.

**Requests**

- Operation 1 requires `client_id`, `session_name`, `source` (with every member of
  Source) and `dpop_jkt`; the rest are optional. Polling requires `client_id`;
  refresh and `/oauth/revoke` accept it without requiring it, and
  `token_type_hint` is optional (RFC 7009).
- A `local_declines` `reason` has one value, `SIGNED_IN_AS_ANOTHER`.
- On operations 5 and 11 both body members are required, and `grantSeconds` is at
  least 1.
- A token response's `session` and `results` are there on polling success; a refresh
  carries no `results` and may leave out `session`, and `refresh_token` when the old one stays good (RFC 6749 §6).
- A broker refuses only a `passbroker/` `User-Agent` older than its floor; the
  header isn't required.
- An OAuth parameter sent twice is `invalid_request`, and an empty one counts as not
  sent (RFC 6749 §3.2). A member of `source` the broker doesn't know is ignored; one
  that is missing is `invalid_request`.
- Operations 5 and 11 take `application/json` alone (`415`), and tell member names
  apart by case. A member sent twice is `400`.

**Codes and tokens**

- A device code works once: after a successful poll it is `invalid_grant`. An
  approval outlives the ask's `expiresAt`, so a poll just after it still succeeds.
- A session that was over before its code was redeemed (revoked, or cancelled by
  `/oauth/revoke` as the person approved) answers `expired_token`. Cancelling an
  approved start ends its session, since nobody holds its credential; the ask stays
  `APPROVED`. A sample's session is over as soon as it is approved, so only cancelling
  it makes the poll answer `expired_token`.
- `/oauth/revoke` takes a device code and nothing else: any other token is `200` with
  no effect, as an unknown one is (RFC 7009 §2.2).
- A client polling early gets `slow_down` and 5 more seconds on its interval, for
  good (RFC 8628 §3.5). Only a waiting ask answers that.

**Asks and grants**

- An `ADD` or `EXTEND` never shortens a live grant. An `ADD` may name a provider that
  is still `GRANTED`, which extends it.
- An `EXTEND` that names a provider with no live grant is `403` `grant-not-active`,
  and an empty one with nothing granted is `422` `validation-error`. Naming a provider
  twice is `validation-error` too.
- A revoke wins over an `EXTEND` that was open when it came. Approving the ask doesn't
  grant that provider again: it comes back `DECLINED`, as `PAUSED_BY_ORG` when the
  organization's pause revoked it (even if lifted since), else `REMOVED_BY_PERSON`. An
  `ADD` can bring it back.
- `end` sets every grant that was `GRANTED` to `REVOKED`, and an ask still open when
  its session ends is `CANCELLED`.
- Operation 11 ignores a provider with no grant on the session (the person may have
  removed it), and marks nothing when it answers `409`. An empty list covers every
  grant, so it is `409` while one is `GRANTED`, and sets the session's own `clearedAt`
  only once the session is over.
- Someone who enters a code for an organization they don't belong to binds nothing:
  the ask stays open and polling doesn't change, so the machine learns nothing.

**The event stream.** Each `data:` object is `type` (the event's name) and the
changed resource under that name: `session`, `grant` or `ask`. A `revoked` event
carries `session`, `reason` and `helpUrl` (an org action), and `revokedBy` when a
person did it. Only two kinds of person can revoke a session, and `revokedBy` says
which: `PERSON` (the session's own person) or `ADMIN` (an Owner or Admin of the
organization who isn't that person). `revokedFrom` (`PHONE`, `CONSOLE`, `MCP`)
comes with every `PERSON` and never with `ADMIN`. The event carries nobody else's name or email: who it was
stays in the organization's audit log (Q16).
Every event has an `id`. A client that sends the last one it saw gets what came after
it and no snapshot; with an id the broker doesn't know, or none, the snapshot is
first. Ids start at 1, so `0` is one it doesn't know. A `session` event follows a
`grant` or `ask` event that changed the session; `revoked` stands alone. The broker closes the stream after the event that says the
session is over, and not when the access token that opened it expires.

**Docs and metadata.** The index is `{openapi, docs, oauthMetadata}`, all URIs, and
a request whose `Accept` includes `text/html` gets `303` to the page instead. The
OAuth metadata always has `issuer`, `device_authorization_endpoint`,
`token_endpoint`, `revocation_endpoint`, `grant_types_supported`,
`response_types_supported` (`["none"]`: there is no authorization endpoint) and
`token_endpoint_auth_methods_supported` (`["none"]`: the CLI is a public client),
since RFC 8414's defaults for the last three would be wrong.

**Status codes**

- An access token that is missing, unknown or expired: `401`, `about:blank`, with
  `WWW-Authenticate: DPoP`. A wrong key is `dpop-proof-invalid`.
- An ask that isn't on the caller's session: `404`, `about:blank`.
- `waitSeconds` past `maxWaitSeconds`: `422` `validation-error`.
- Minting a provider that was never granted: `403` `grant-not-active`.
- An unknown provider on operation 1: `400` `invalid_request`.
- A rate limit: `429` with `Retry-After`, `about:blank`, or on an OAuth endpoint
  `temporarily_unavailable`.

**Operation ids** are `startSession`, `requestToken`, `revokeDeviceCode`,
`getSession`, `watchSession`, `createAsk`, `getAsk`, `cancelAsk`, `mintToken`,
`endSession`, `listProviders`, `confirmCleared`, `getConfig`, `getOAuthMetadata`,
`getIndex`, `getOpenAPIDocument` and `getDocs`.

## Errors

Every error from a `/session/v1` route is `application/problem+json` (RFC 9457) with
`type` `https://api.passbroker.io/problems/<slug>` and `instance` the
`Passbroker-Request-Id`. The CLI branches on `type` only. Each `type` URI
dereferences (it may redirect) to a public help page for that problem, as RFC 9457
suggests; for the refusals that page is the FAQ the CLI points to. `problems/number-mismatch` is a help page only:
no `/session/v1` route returns it, and it is the `helpUrl` of an ask ended by
`NUMBER_MISMATCH`.

| Slug | Status | CLI says |
|---|---|---|
| `session-over` | 403 | `session brave-otter ended; run passbroker start`; with `revokedReason`, F8's refused line instead (exit `5`) |
| `grant-not-active` | 403 | `gcp not granted; run passbroker add gcp`; with `revokedReason` `PAUSED_BY_ORG`, `ORG_PAUSED` or `MEMBER_SUSPENDED`, F8's refused line instead (exit `5`) |
| `ask-pending` | 409 | `waiting on ask 42; run passbroker status --wait` |
| `grant-not-revoked` | 409 | internal bug (`serve` confirmed a grant still granted); report it |
| `provider-unknown` | 422 | `no provider "gpc"; see passbroker help providers` |
| `grant-too-long` | 422 | `gcp allows up to 12h in this organization` (exit `3`) |
| `provider-refused` | 502 | `gcp: Google refused a new token: <the provider's error>`, as the provider's error, not a refusal (exit `1`) |
| `cli-too-old` | 400 | `passbroker 0.2.4 is too old for this broker (0.3.0 or later); upgrade: brew upgrade passbroker` (exit `3`) |
| `attestation-invalid` | 422 | names the check that failed |
| `dpop-proof-invalid` | 401 | `this machine's session key doesn't match; run passbroker end, then start` |
| `idempotency-key-reused` | 422 | internal bug; report it |
| `idempotency-key-malformed` | 400 | internal bug (the key is missing or malformed); report it |
| `validation-error` | 422 | internal bug (a request that doesn't validate, an unknown member included); report it |
| `org-suspended` | 403 | refused: the organization is suspended (exit `5`, "Refusals") |
| `org-paused` | 403 | refused: the organization has paused access (exit `5`) |
| `member-suspended` | 403 | refused: your membership in the organization is suspended (exit `5`) |
| `provider-paused` | 403 | refused: the organization paused every provider asked for (exit `5`) |

A problem has `type`, `title`, `status` and `instance`, `detail` when there's
something to say, and these members for what the CLI prints: `minimumCli`
(`cli-too-old`); `provider` (`provider-unknown`, `grant-not-active`,
`grant-not-revoked`, `grant-too-long`, `provider-refused`); `revokedReason` and
`helpUrl` (`grant-not-active`, and `session-over` once an organization action has
revoked the session); `maxGrantSeconds` (`grant-too-long`); `askId` and
`number` (`ask-pending`); and `errors`, each `{detail}` with one of `pointer`,
`parameter` or `header` (`validation-error`, `idempotency-key-malformed`).

OAuth endpoints answer RFC 6749 `{error, error_description}`. Two rows of the table
reach them, and keep their status with the slug as `error`: `cli-too-old` (`400`,
on any of them, with `minimum_cli`) and `attestation-invalid` (`422`, from device
authorization, the only call that takes an attestation). `429` carries
`Retry-After`, which the CLI honors. A non-problem error body (a proxy's) is
`about:blank` with its status.

## Versioning and compatibility

- The contract major is `1`, in the path. Additive changes don't bump it. Released
  CLIs stay installed for years, so clients ignore unknown members and unknown enum
  values, and servers keep every field a released CLI sends.
- The refusal reasons (`endReason`, `PAUSED_BY_ORG`) are a closed list. Adding one
  is an additive change, a minor release of the contract and the CLI, never a major;
  a CLI that meets a reason it doesn't know treats `ORG_*` and `MEMBER_*` ones as a
  refusal and prints the `helpUrl`.
- `api/contract/session-v1.yaml` in this repo is the source of truth and this spec
  explains it; `make generate` writes the Go types from it. CI runs
  `oasdiff breaking` against the last release tag that has the document. There a
  new enum value or union member is a warning, since clients ignore what they don't
  know, and a dropped request member is an error, since servers keep what a
  released CLI sends. A dropped response member, optional ones included, is an error
  too, since a released CLI may read it (`api/contract/oasdiff-severity.txt`).
- `v1` is a draft until launch brings the first outside users and `v1.0.0`
  declares it stable (roadmap m8). Before then a breaking change is a minor CLI release with a changelog
  call-out; after, it's `v2` beside `v1`.
- The commercial monorepo consumes the contract and the conformance suite only
  through a release tag (submodule or Go module version), never `main`.

### Which CLI works with which broker

Decided by the Owner 2026-12-24, and defined here, in the open repo, not by the
broker. The CLI is a session/v1 client only; the native apps use the private API
and aren't covered by this.

- **The contract has a minor version.** `api/contract/session-v1.yaml`'s `info.version`
  (`1.4.0`) rises with each additive change, released with this repo's tags.
- **`api/contract/compat.yaml`** says, for each release: the contract
  version it implements (`contract: 1.4.0`), and the oldest CLI a broker built from
  it accepts (`minimumCli: 0.3.0`). The commercial broker reads it from the release
  tag it consumes, so raising the floor is a PR here and reaches the broker by the
  Renovate bump. The floor rises only for a security fix, or before `v1.0.0` for a
  breaking change, and the changelog calls it out. It starts at `contract: 1.0.0`
  and `minimumCli: 0.1.0`, the first CLI release, so nothing is refused until a
  floor is needed (2026-12-24).
- **Both sides say their version on every call**, the OAuth endpoints included. The
  CLI sends `User-Agent: passbroker/0.3.1 session-v1/1.4.0` (the contract version it
  was built from); the broker answers with `Passbroker-Contract: 1.4.0`.
- **The broker refuses an older CLI** with `400` `cli-too-old`, naming the minimum
  and how to upgrade, before anything else.
- **A build that isn't a release says `dev`** (`passbroker/dev session-v1/1.4.0`), and
  no broker refuses it. Versions compare as SemVer does (`0.3.0-rc.1` is older than
  `0.3.0`; `+abc1234` changes nothing), and one that isn't SemVer, the shorthand
  `0.3` included, isn't older than anything. The floor keeps old releases from
  failing in ways they can't explain. It isn't a security boundary, since any client
  can send any `User-Agent`.
- **The CLI never refuses a broker of its contract major up front** (Q17). When a
  call fails and `Passbroker-Contract` shows a lower minor than the CLI was built
  from, the CLI prints the real error, exits with that error's code, and adds one
  line under it: `this broker speaks session/v1 1.3; this passbroker was built for
  1.4`. This is mainly for the hosted broker, which takes a new contract only once it
  has been updated and deployed, so for a while after a release it can be a minor
  behind; the fake and self-built brokers can be too.
- **A new OAuth parameter that matters is echoed in the response.** Those routes
  ignore unknown parameters (RFC 6749 §3.2), so the echo is how a CLI knows an older
  broker didn't drop it.
- `doctor` prints both versions; the fake broker reads the same `compat.yaml`, and
  the conformance suite checks the `cli-too-old` refusal and that a `404` still says
  the broker's version.

## Conformance suite

`api/conformance/` (a public package, importable by the commercial repo, so a
labeled exception to "everything in `internal/`") runs black-box over HTTP against a base URL:
`conformance.Run(t, conformance.Target{...})`, each area a subtest. The person's side
(approve, deny, revoke) isn't in this contract, so the suite takes a `Person`
interface the target supplies: the fake implements it with its control API, the
commercial repo with a test device key against its private API. The target also
names the person's organization, a `login_hint` for them, and three providers they
have connected and the organization allows (`gcp`, `github` and `azure` unless it
says otherwise).

It covers: every state transition in the diagram, the device-code errors, DPoP
binding (a token replayed with a different key fails), idempotent `end`, one open
ask, mint after revoke, confirm cleared after a revoke (and its `409` before one),
the event stream's snapshot, heartbeat and `revoked` (by the person and by an admin,
with no email address the session didn't already have), the poll fallback's `304`,
strict decoding (unknown member gives `422`), every problem slug above, and each
refusal: a `START` that binds in a refused org ends at once with its `endReason`,
operation 5 fails up front, a mixed ask declines the paused provider with
`PAUSED_BY_ORG`, and a pause or suspend sends `revoked` with its reason, which
operation 3 then carries too. The `Person` interface revokes a session as the person
or as an admin, and gains the hooks to cause each refusal (suspend a member, pause a
provider or every provider, suspend the org, each with its undo), and one to make a
provider refuse to mint, for `provider-refused`. It also covers grant length: a
`grant_seconds` past 129600 fails, an `ADD` past the session's `maxGrantSeconds`
fails `grant-too-long`, the same for a `LOCAL` session. And it covers the `cli-too-old`
refusal, the version on a `404`, the public routes (catalog, config, docs, OAuth metadata), and every
response's headers and its schema in the OpenAPI document, each event's data
included.

It doesn't cover an ask held open
by a sign-up (`signupAskSeconds`), which `Person` has no way to start.

**Time.** A target whose time can be moved supplies a `Clock`; the suite then signs
its proofs with that time and moves it instead of waiting. The fake's is its
`--fake-clock` control. Without one the suite waits for real, and skips, saying so, a
case that would wait longer than `MaxWait` (a minute): an ask's expiry and an access
token's need 5 and 10 minutes with today's config. A broker passes when it runs with
a `Clock`, or a `MaxWait` long enough, so that nothing is skipped.

**Running it elsewhere.** The suite changes what the person and the organization can
do and undoes it, so it runs against an organization nothing else is using, one case
at a time. In this repo `make ci` runs it against the fake, on a `Clock`, asking for
nonces, and on the wall clock, and then against a fake broken in one way per area,
from outside, which it must fail.

## Open questions

- **Q1. Wire binding.** (a) REST + OpenAPI 3.1, SSE for the stream (Recommended):
  meets the house API rules and matches lolay's other APIs; small public contract.
  (b) Connect, as decided 2026-12-02: one `buf generate` for four clients, but a
  labeled departure from the error, envelope and idempotency rules, and a second
  shape across lolay's products.
  Answered: (a), 2026-12-09.
- **Q2. Device grant + DPoP as the start and key-binding mechanism.** (a) Yes
  (Recommended): two RFCs, off-the-shelf in Go (Zitadel's `oidc`, or Fosite), and
  the design notes already name RFC 8628. (b) A custom `CreateSession` call with a signed
  challenge: simpler to read, nothing to reuse.
  Answered: (a), 2026-12-09. Revised the same day: the code (typed, scanned or a
  universal link) is the main path; a push to a person named in advance
  (`login_hint`, attestation) carries a number to pick, as every push does.
- **Q3. Who finishes a pending START, and how Ctrl-C cancels it.** (a) `serve`
  polls operation 2 for `start` and `status --wait`, and Ctrl-C cancels the START
  by revoking its device code (RFC 7009) (Recommended): one poller, and a cancelled
  start ends at once. (b) Each waiting command polls on its own, and a cancelled
  start is left to expire. Answered: (a), confirmed by the Owner 2026-12-16.
- **Q4. When the device authorization returns `number`.** (a) Whenever a hint or an
  attestation was sent, whether or not a push goes out, so the response can't
  reveal an account (Recommended). (b) Only when a push goes out. Answered: (a),
  confirmed by the Owner 2026-12-16.
- **Q5. When a session whose grants were all revoked ends.** (a) It stays `ACTIVE`
  until its last grant's `expiresAt`, so a revoked provider can be added back
  (Recommended). (b) It ends with its last grant's revoke. Answered: (a), confirmed
  by the Owner 2026-12-16.
- **Q6. An ask that outlives 5 minutes during sign-up.** (a) The CLI polls past
  `expires_in` until `expired_token` and follows the `expires_in` the broker sends
  with `authorization_pending` while sign-up runs (Recommended). (b) The CLI expires
  the ask on its own clock. Answered: (a), confirmed by the Owner 2026-12-16.
- **Q7. What `login_hint` takes.** (a) A sign-in email, a username or an account id,
  so the CLI can keep the last approver's id (Recommended). (b) Email or username
  only. Answered: (a), confirmed by the Owner 2026-12-16.
- **Q8. Maximum grant.** (a) 36 hours on Free and Pro, so one long unattended run is
  covered up front, then Extend; Enterprise sets its own by policy (Recommended).
  (b) 24 hours, as the design notes had it on 2026-12-11. Answered: (a), decided by
  the Owner 2026-12-21 ("Grant length").
- **Q10. A separate cap for `LOCAL`.** (a) `LOCAL` only on positive evidence of a
  desktop login, anything else `OTHER`, and `LOCAL` capped at 1 hour. (b) No separate
  cap: `LOCAL` gets the same maximum as an agent session. (c) No markers means
  `LOCAL` at 1 hour, and runners set `PASSBROKER_PLATFORM` to escape it. Answered:
  (b), decided by the Owner 2026-12-22. The person approving is the same either
  way, and an unmarked self-hosted runner would otherwise break a long run.
- **Q11. Who sets the timings.** (a) The broker sends each value on the response
  that needs it, as server config with today's numbers as defaults. (b) Only the
  ask length and poll interval. (c) (a), plus a config call the CLI reads first.
  Answered: (c), decided by the Owner 2026-12-24 (operation 12), the values held in
  memory in native types so an agent or another process can't change them.

- **Q12. How a successful START reports declined providers.** (a) `results` on the
  polling success, the same shape as `access_denied`'s, required there
  (Recommended): the CLI needs it for cli.md F1's declined line. (b) The CLI reads
  the START ask, which needs the ask's id and another call. Answered: (a),
  2026-12-24, confirmed with the merge of the OpenAPI document.

- **Q13. How a refused START names the organization.** (a) An optional
  `organization` on `access_denied`, only for the three organization refusals and
  only once the session is bound (Recommended): cli.md F8 needs the name, and no
  Session is returned. (b) F8 says "your organization" when the CLI wasn't told
  one. Answered: (a), 2026-12-24, confirmed with the merge of the OpenAPI document.

- **Q14. How `status` knows what the organization doesn't allow.** (a) `notAllowed`
  on the Session, by id, once approved (Recommended): cli.md F7 shows it for a
  provider nobody asked for. (b) Only from an ask's `NOT_ALLOWED_BY_ORG` results,
  which name just the providers asked for. Neither the catalog, the same for
  everyone, nor `requestable`, which also leaves out what isn't connected, can say.
  Answered: (a), 2026-12-24.

- **Q15. Why access stopped, with the stream down.** (a) Operation 3 carries the
  `revoked` event's reason and `helpUrl`: `revokedReason` and `helpUrl` on the
  Session and its grants, on the `session-over` problem, and on a refresh's
  `invalid_grant` (Recommended). (b) Only
  the stream says why. Answered: (a), 2026-12-24. Who revoked stays on the event.

- **Q16. What the `revoked` event says about who revoked.** (a) A role, `PERSON`
  or `ADMIN`, with `revokedFrom` only for `PERSON` (Recommended): the machine can
  say whether its own person stopped it without learning who anyone else is or
  where they were. (b) The revoker's email: an admin's address reaches a machine
  they never signed in to. (c) Nothing: the terminal can't say whether to ask the
  person or an admin. Answered: (a), 2026-12-24.

- **Q17. What the CLI does with an older broker.** (a) Never refuse it up front;
  when a call fails, print that error with its own exit code and one line under it
  naming both versions (Recommended): the CLI keeps working with a broker that serves
  what it asks for, and no error is replaced. (b) Explain only a `404` or an
  unknown-member `422`, in place of the error: it misses a new enum value, method or
  query parameter, and hides what a missing ask's `404` means. (c) Refuse up front
  from the minor alone: every additive release would cut off a broker not yet
  updated. Answered: (a), 2026-12-25.

## Appendix: the Connect mapping not taken

Q1 chose REST; this is what option (b) would have been, kept for the record and not
built. `passbroker.session.v1.SessionService` with `StartSession` (1), `PollSession`
(2), `RefreshCredential` (2), `GetSession` (3), `WatchSession` (4, server stream),
`CreateAsk` (5), `GetAsk` (6), `CancelAsk` (7, taking the device code for a START in
place of the RFC 7009 revoke), `MintToken` (8), `EndSession` (9), `ListProviders`
(10, `NO_SIDE_EFFECTS`, `GET`-eligible), `ConfirmCleared` (11). Same messages and
enums; errors become Connect codes with the slug in an `ErrorInfo` detail.
