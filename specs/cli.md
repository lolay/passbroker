# passbroker CLI

Status: approved 2026-12-24 (the Owner's review). Owner: not needed. Built so far:
the release pipeline ([releasing.md](releasing.md), `v0.1.0` released 2026-12-26), the root
command with `--help`, `--version`, `--quiet`, `--no-color`, `help`, `completion`
and `man` (roadmap m2); the session/v1 types in `internal/broker/gen`, `compat.yaml`,
the [Makefile](#makefile)'s contract targets, the fake broker (`api/fake/cmd/fakebroker`,
`make fake-run`, [fake-broker.md](fake-broker.md)) and the conformance suite (m3).
`status`, `start`, `add`, `extend`, `end`, `try`, `token`, `config` and `serve` are
stubs until m4: they take any arguments, and any flags after the command name, and exit
`3` with `not built yet`. Everything else below is planned.

The open-source CLI an agent session (or a person at a terminal) runs to borrow the
person's identity at each provider for a short, approved, revocable grant. It speaks
[session/v1](session-v1.md) to a broker, and [fake-broker.md](fake-broker.md)
stands in for the broker while the commercial service is built.

This spec is the product's CLI design notes (their decisions through 2026-12-09)
turned into a build contract. It decided what the notes left open and gives the
date: the Owner approved those with this spec on 2026-12-21, and confirmed the
contract calls it shares with session/v1 on 2026-12-16. It doesn't reopen what the
notes settled.

## Principles

- **Built for ephemeral cloud runners and self-hosted agents first.** The usual
  machine has never seen Passbroker, will be destroyed without `end`, has no
  keychain, browser or person at its terminal, and shows the agent a command's output
  only when it exits. Every default assumes that machine. A developer's own host, a
  persistent VM and a person running the CLI by hand outside any agent still work,
  and never at the cost of the first case.
- **Commands are the steps in an empty session.** `status`, `start`, `add`,
  `extend`, `end`. An agent maps each step to one command without knowing the
  session's state; a command run at the wrong step names the right one.
- **The CLI never approves.** Approving is the person's act on a trusted device. No
  command, flag or message uses the word as a verb the CLI performs.
- **Native hooks, no wrapper.** After a grant, plain `gcloud`, `aws`, `gh`, `git`,
  `kubectl` and the SDKs act as the person. No `exec`, no `shell`, no `env` to
  source.
- **Someone else's login is never touched.** That provider is declined with the fix.
  A login a Passbroker session left behind isn't someone else's: the CLI replaces it
  (F4).
- **Fail closed, clean up always.** `end` is idempotent and works offline.

## Commands

```
passbroker status  [--wait] [--json]
passbroker start   [provider...] [--for 30m] [--org acme] [--name brave-otter] [--no-wait] [--no-qr] [--qr-file qr.png] [--json]
passbroker add     <provider...> [--for 30m] [--no-wait] [--json]
passbroker extend  [provider...] [--for 30m] [--no-wait] [--json]
passbroker end     [--json]
passbroker token   <provider> [--for-hook git|kube]
passbroker doctor  [--json]
passbroker config  [--refresh] [--json]
passbroker try     [--no-qr] [--qr-file qr.png] [--json]
passbroker help    [command | agents | providers]
passbroker completion <bash|zsh|fish|powershell>
passbroker man
passbroker serve                      (hidden: started by start, stopped by end)
```

Global flags: `--account`, `--config-dir`, `--quiet`, `--verbose`, `--no-color` (and `NO_COLOR`), `--locale`, `-h`/`--help`,
`-v`/`--version`. `start` and `add` also take the tool config flags ("Where the tools'
config goes"). Providers are positional and lower-case catalog ids (`gcp`,
`aws`, `azure`, `github`, `databricks`, `kubernetes`, ...). Because `help`,
`completion` and `man` are commands, no provider may take those names.

**`--for`** sets the grant: how long the session can keep getting fresh tokens, not
the life of any one token (`serve` renews those inside it). It takes a Go duration
(`30m`, `2h`, `36h`). The default is `grant:` in `.passbroker.yaml`, else the
broker's `defaultGrantSeconds` (30 minutes today; session/v1 operation 12).
A grant can be up to 36 hours on Free and Pro, so one long unattended run asks once,
up front: `passbroker start gcp --for 36h`. Past that it takes an `extend`. On
Enterprise the organization's policy sets the maximum. A `local` session (no
agent platform detected, source platform `LOCAL`) gets the same maximum
([session-v1.md](session-v1.md) "Grant length" and Q10,
decided 2026-12-21). More than the broker's `maxGrantSeconds` (36 hours today) is a
usage error before the ask goes out (exit `3`); more than the session's own maximum gets `grant-too-long`, which names it
(exit `3`). Before the session binds, the CLI can't know the organization's
maximum: the approval offers no more than it, and the result block's `until` says
what was granted. The person can shorten a grant in the approval.

A provider's own session length can end access sooner, whatever the grant says:
Google Cloud session control (at most 24 hours, unless the Workspace admin exempts
Passbroker) and IAM Identity Center's session duration (8 hours by default) both
do. The CLI reports that as the provider's error, not a Passbroker one: `token`
and `serve` print `gcp: Google refused a new token: <the provider's error>` with the
provider's setting to check (`passbroker help providers` names it), and `token`
exits `1`. `help agents` tells an agent planning a run past 8 hours to check these
first.

**Removed in the design notes; do not bring back:** `login`, `request`, `setup`, `wait`,
`revoke`, `logout`, `restore`, `shell`, `exec`, `put`, `env`, `mcp`, `tray`,
`sessions`, `--force`, `--transport`. (`put` and `env` return with results
locations, a later milestone.)

### `status`

What this machine has and could get. With no session it makes no broker call
(decided 2026-12-21): it reports platform detection, what the platform provides, and
`no session; run passbroker start <provider>`. With a session it reads the session
from the broker and shows every provider as `granted` (with expiry),
`platform-provided`, `pending`, `requestable` or `not-allowed`; while the START ask is
open it shows `pending` and the approve link from `session.json`, since there's no
access token yet. `--wait` blocks until an open ask settles (through `serve` for a
START), then prints the result block.

### `start`

Makes the session and asks for providers (or the `.passbroker.yaml` defaults, or
the org's defaults when neither names any). Steps: make the session key, detect the
platform and any attestation, check each provider's existing login on this machine,
call device authorization, print the ask, launch `serve`, wait. The source's
`repository`, `ref` and `commit` come from git in the working directory (the
`origin` remote's `owner/name`, the current branch or tag, `HEAD`); outside a git
checkout they're empty, and git missing is not an error. With a live
session it changes nothing: `session brave-otter is live; run passbroker add aws`.
`--name` overrides the proposed name; the broker may still suffix it.

**Code first** (decided 2026-12-09). The session starts tied to no one. `start`
prints a code (`K7QX-9P2M`), a link (`https://app.passbroker.io/a/K7QX9P2M`, a
universal link that opens the app on a phone that has it and the web approve page
otherwise) and, on a terminal at least 40 columns wide, a QR code of that link. The
person taps the link (in the Claude app showing the agent's output, say), scans the
QR, or types the code in the app or on the web; that binds the session to the
account they're signed into, they approve, and the CLI carries on. No account, no
flag, no environment setup needed. Having the code already proves the person saw
this session's output.

**Push, for power users.** `PASSBROKER_ACCOUNT` (your email or username, set once as
an environment variable in the Claude cloud environment's or self-hosted runner's
settings), `--account`, the account this config directory last approved with, or an
attestation that names the person let the broker push the ask straight to their
phone, so there's nothing to type. The name is only a hint: the push carries a
two-digit number the CLI also prints, and the person picks it from three (in the
app, or right in the notification) before anything is bound.
Pushes from hints are rate-limited and quiet ([session-v1.md](session-v1.md)), so
naming someone else's account can't flood them. The code, link and QR are still
printed, so either path works.

Org resolution: `--org`, then `.passbroker.yaml` `org:`, then the person's last
active org. An attested session whose platform account is registered to an org
goes there.

### `add`

Asks for more providers on the live session. The session is already bound to a
person, so the ask goes to their phone as a push with a fresh number to pick,
approved with Face ID or an authenticator code; asks are rate-limited. `--for` sets
the new providers' grant, which may end at a different time from the others'. With
no session: `no session; run passbroker start aws`.

### `extend`

Asks to extend every grant, or the named ones, by `--for` from now: a push to the
person's phone, approved like `add`, up to the same maximum as `--for` on `start`
(each extend counts from now). The phone also offers Extend on its own, 5 minutes before a
grant ends (an hour before, for grants over 4 hours); that path needs no CLI call.

### `end`

No approval. Stops `serve`, removes every credential and config line it wrote
(from the manifest, below), tells the broker, prints the session link. If the
broker is unreachable it still cleans up, leaves a retry for the next run of any
command, and the grant expires on its own. Idempotent: the agent's panic button and
the cleanup after a crash. The plugin's `SessionEnd` hook runs it.

### `token`

Prints a token in the provider's shape to stdout and nothing else. It's what
`credential_process`, the git credential helper and the kube exec plugin call, and
the escape hatch for env-only tools: `FOO_TOKEN=$(passbroker token foo) foo deploy`.
It reads `serve`'s cache over the local socket and only calls the broker on a miss.
Formats: `gcp`, `github`, `azure`, `databricks` print the bare access token; `aws`
prints the `credential_process` JSON (`Version: 1`); `kubernetes` prints an
`ExecCredential`. `--for-hook git` and `--for-hook kube` select the helper
protocols (decided 2026-12-21; the adapters write these flags into the tools' config).

### `doctor`

A triage-style board (`[✓] [!] [✗] [ℹ]`): binary version and update, the broker's
session/v1 version beside this CLI's ([session-v1.md](session-v1.md)
"Which CLI works with which broker"), platform
detection and attestation, broker reachable and clock skew under 60s, state
directory permissions, `serve` alive and its socket, each installed hook pointing at
this binary, other people's logins, and leftovers from a session that never ended
(with the command to clean them).

**A host the network refused.** A cloud environment on a limited network (Claude
Code's Limited level, the default for a new environment) allows a fixed list of
hosts, and the broker isn't on it: its default list has `*.googleapis.com`,
`accounts.google.com` and `*.amazonaws.com`, but not the broker's host, nor Azure's
`management.azure.com`. When an egress proxy refuses a host (a `403` from the proxy
rather than from the host, or a refused `CONNECT`), every command says which, in one
line the agent can relay: `api.passbroker.io isn't reachable from this environment;
add it to the environment's allowed domains`, and exits `1`. `doctor` checks the
broker and each provider host the platform's adapters use, the same way (decided
2026-12-10).

**Behind a self-hosted Agent Proxy** (decided 2026-12-25, planned for m5). Claude Code's
[self-hosted Agent Proxy](https://code.claude.com/docs/en/self-hosted-agent-proxy) sits
between a session and every host it calls. An organization admin decides which hosts pass
and can save a credential for a host. The CLI works there, with these differences:

- **The fix for a refused host is an admin's.** The line reads `api.passbroker.io isn't
  allowed through this environment's Agent Proxy; ask an admin to allow GET and POST to
  it in a Claude Tag bundle`. It names the methods because a new entry there is
  read-only, which lets `doctor` reach the broker and still fails `start`.
- **A saved credential wins over the grant.** By default the proxy replaces a tool's
  `Authorization` header on a host the organization saved a credential for, so an
  approved `gcloud` can run as a service account. After it installs a hook, each adapter
  asks the provider who the caller is, where the provider has such a call, and compares
  the answer with the person the grant acts as, in that provider's own terms (AWS answers
  with a role's ARN, not an email). The grant's `identity` is display only, so an adapter
  that can't tell the two apart says nothing. A clear mismatch prints
  `[!] gcp: calls run as ci@acme.example, not alex@example.com; this environment's Agent
  Proxy replaces your credential`. The grant stays: clearing it wouldn't change who the
  calls run as. The check proves only the host it calls, so `start`, `add` and `doctor`
  also say once that the proxy may replace a credential on other hosts.
- **`github` is declined on this machine**, with the reason `this environment's Agent
  Proxy removes GitHub tokens`, unless the platform already provides GitHub
  (`platform-provided`). It's left out of the ask and the reason is printed here only:
  session/v1's `local_declines` has no reason for it, so none is sent. If nothing else
  was asked for, there's no ask and `start` or `add` exits `2`.
- **The session starts unverified.** The session token there works only through the
  proxy, so no broker can verify it, and the CLI doesn't send it as an attestation.
- **The event stream may not pass.** The proxy's docs rule out WebSockets and gRPC and
  don't mention server-sent events; `serve`'s poll fallback covers it either way.

The CLI must be sure it's behind this proxy before it says so: a proxy variable alone
proves nothing, since other environments set one. Which signal it uses is settled in m5.

### `config`

Prints the broker's config (session-v1 operation 12) as this machine holds it: each
field in a readable duration (`ask 5m`, `fail closed 2m`), where it came from
(`serve`, or fetched for this command), and when the copy expires. `--refresh` makes
`serve` refetch from the broker now instead of waiting for its copy to expire, then
prints the new values; with no `serve` running it just fetches. Rarely needed (added
by the Owner 2026-12-24): a person or an agent would reach for it only after a
broker-side change they were told about. It sets nothing: there's no flag, file or
variable that changes a value, and the only source stays the broker.

### `try`

A sample approval, to see Passbroker work end to end on this machine without a
connected provider. It starts a session marked sample (device authorization with
`sample=true`, no providers), prints the code, link and QR as `start` does, and
waits. The approval screens say "Sample: grants nothing". When the person approves,
the session ends at once with no grants, and the CLI prints
`Success! Passbroker works here. Approved by alex@example.com.` and exits `0`; no
`serve`, no hooks, no session left to end. Denied exits `2`, unanswered `1`. With a
live session it still runs, alongside it: its key lives in memory only and it writes
nothing to the config directory, so the live session's key and state are untouched. The console's setup step (W4) hands agents
a prompt that runs it.

### Help topics

`passbroker help agents` prints the agent guide (the same text as the plugin's
skill). `passbroker help providers` prints the catalog with each provider's
delivery, what it writes, and any setting of the provider's that can end a grant
sooner (Google Cloud session control, IAM Identity Center's session duration). Both are cobra help topics, not commands.

## Flows (the terminal "screens")

The mock output below is the contract for golden tests. Marks are one column wide,
never emoji: `⠋` asking (cyan), `✓` granted (green), `+` added (green), `–`
platform-provided (grey), `⊘` declined (grey), `↺` replaced a Passbroker leftover
(grey), `✗` failed or revoked (red).

### F1. First start, on a terminal

```text
$ passbroker start gcp github
passbroker · session brave-otter (claude, lolay/agent-images)

  ▄▄▄▄▄▄▄ ▄ ▄▄ ▄▄▄▄▄▄▄   Approve this session:
  █ ▄▄▄ █ ▀█▄▀█ █ ▄▄▄ █   scan, or open https://app.passbroker.io/a/K7QX9P2M
  █ ███ █ ▄▀ ▀▄ █ ███ █   or enter K7QX-9P2M in the Passbroker app
  █▄▄▄▄▄█ █ ▀ █ █▄▄▄▄▄█   or at app.passbroker.io
  ▄▄ ▄ ▄▄▄██▀▄▄ ▄  ▄ ▄
  ...                     (QR abridged here)

  ⠋ gcp
  ⠋ github
  Expires in 4:48 · Ctrl-C to cancel
```

After the person approves (here with GitHub removed and Azure added), the live area
is replaced by the result block:

```text
Signed in as alex@example.com in acme · session brave-otter (claude, lolay/agent-images)
  ✓ granted     gcp      until 14:32
  + added       azure    until 14:32 · added by you in the app
  ⊘ declined    github   removed by you
2 granted · asked for 2, 1 added, 1 declined
https://app.passbroker.io/acme/sessions/brave-otter
```

Exit `0`. Ctrl-C cancels the ask (session-v1 operation 7, by its device code) and exits `130`. With a known
account (push path) the right-hand text leads with `Sent to your phone: pick 42`,
and the code lines follow. `--no-qr` drops the QR; it's never printed when stdout
isn't a terminal.

`--qr-file <path>` also writes the QR as a PNG of the link to that path, for an
agent whose chat can show an image (decided by the Owner 2026-12-24, Q5). It's off by
default: a person at a terminal gets the inline QR above, and the agent guide tells
agents to pass the flag. The CLI deletes the file when the ask ends (approved,
cancelled, expired) and won't overwrite a file it didn't write (exit `3`).

### F2. Agent start, output only at exit

```text
$ passbroker start gcp --no-wait
passbroker · session brave-otter (claude, lolay/agent-images)
Approve: https://app.passbroker.io/a/K7QX9P2M (or enter K7QX-9P2M in the Passbroker app)
Next: passbroker status --wait
```

With `--qr-file`, a line `QR: /tmp/passbroker-qr.png` follows the approve line.

Exit `0` with the ask open. The agent relays the link (or calls the hosted
connector's `approve` tool), then:

```text
$ passbroker status --wait
waiting for approval…
Signed in as alex@example.com in acme · session brave-otter (claude, lolay/agent-images)
  ✓ granted     gcp      until 14:32
1 granted
```

When stdout isn't a terminal, the start output is F2's three lines followed by
`waiting for approval…` and the result block: no spinner, no redraws. The terminal
check runs once at startup, as ghx's `ui.SetupTerminal` does.

### F3. No account yet

```text
$ passbroker start gcp
passbroker · session brave-otter (local, ~/src/acme)

  Passbroker lends this session your own Google Cloud login for 30 minutes,
  after you approve it on your phone or at app.passbroker.io.
  You don't have an account yet. Open this link to make one; this session
  waits and asks for your approval as soon as you're in:

  https://app.passbroker.io/approve?code=K7QX-9P2M

  ⠋ waiting for sign-up · expires in 4:48
```

Once the person starts signing up, the countdown follows the broker's `expires_in`
(up to 15 minutes). Then F1 from the approval on.

### F4. Someone else is signed in

```text
  ⊘ declined    gcp      gcloud is signed in as sam@example.com on this machine
                          sign them out first: gcloud auth revoke sam@example.com
```

Decided before the ask is sent: that provider is left out of the ask, sent as a
`local_declines` entry so the approval screen shows it greyed with the reason, and
reported, so the person isn't asked for something the CLI won't install.

A sign-in Passbroker made is not someone else's, whoever approved it (decided by the
Owner 2026-12-24). The CLI knows its own by the marker each adapter writes into the
tool's config: the Passbroker-named gcloud configuration, a git or gh helper that
runs `passbroker`, the `passbroker` AWS profile, a kubeconfig `exec` user that runs
`passbroker`. Not by the manifest alone, since an ephemeral machine may have lost
the config directory that wrote it. When the session that wrote it is the live one
in this config directory, `start` names it, as a second `start` always does.
Otherwise it's a leftover (an `end` that never ran, a lost config directory, an
earlier person on a shared machine): the CLI signs it out, restoring the prior
values from that session's `written.json` when it can find it and removing only
Passbroker's entries when it can't, puts the provider in the ask as usual, and
reports it:

```text
  ↺ replaced    gcp      a previous Passbroker sign-in (sam@example.com, session quiet-heron)
```

The leftover's tokens are short-lived and its session has ended or lost the key it
mints with, so signing it out takes nothing live from anyone. Only a sign-in
with no Passbroker marker is declined.

### F5. Add, extend, end

```text
$ passbroker add aws --for 2h
  Approve on your phone: pick 17
  ⠋ aws
...
  ✓ granted     aws      until 16:05

$ passbroker extend --for 1h
  Approve on your phone: pick 63
...
  ✓ extended    gcp      until 15:32
  ✓ extended    aws      until 16:05 (already longer)

$ passbroker end
Ended brave-otter · gcp, aws cleared · https://app.passbroker.io/acme/sessions/brave-otter
```

### F6. Revoked from the phone

`serve` prints to the session's terminal (stderr of the process that started it,
and the log), clears every hook within a second of the event and confirms that to
the broker, which turns the person's Revoking into Revoked:

```text
✗ access revoked by you from the Passbroker app · gcp, aws cleared
```

When an Owner or Admin of the organization revoked someone else's session:

```text
✗ access revoked by an admin · gcp, aws cleared
```

The line names a role, never an email: who it was stays in the organization's audit
log, not on the machine ([session-v1.md](session-v1.md) Q16). Only the event says
the role, so when the poll fallback is what sees the revoke, the line names nobody:

```text
✗ access revoked · gcp, aws cleared
```

The next `gcloud` call fails with the tool's own "no credentials" error; the
`PostToolUse` hook then suggests `passbroker start`.

### F7. Status

```text
$ passbroker status
session brave-otter (claude, lolay/agent-images) in acme · ends 14:32
  ✓ granted            gcp          until 14:32
  – platform-provided  github       Claude Code's GitHub proxy
  · requestable        aws, azure
  ⊘ not-allowed        databricks   not allowed in acme
```

`requestable` is the Session's `requestable` and `not-allowed` its `notAllowed`
([session-v1.md](session-v1.md) operation 3). The provider catalog is the same for
everyone, so it can't say what an organization allows.

`·` joins the marks table as `requestable` (grey) (decided 2026-12-21).

### F8. Refused

Decided 2026-12-10. When the broker refuses (an ask ended with `ORG_SUSPENDED`,
`ORG_PAUSED` or `MEMBER_SUSPENDED`, or a call failed with `org-suspended`,
`org-paused`, `member-suspended` or `provider-paused`; [session-v1.md](session-v1.md)
"Refusals"), the CLI prints one line and exits `5`, so an agent stops instead of
trying again another way:

```text
✗ refused: acme is suspended. Passbroker won't accept new asks for it, and retrying won't help. https://api.passbroker.io/problems/org-suspended
```

The reason's words: "acme is suspended", "acme has paused all access", "your
membership in acme is suspended", "acme has paused github" (every provider asked
for). The URL is the `helpUrl` or problem `type`, a public help page for the reason.
A paused provider in an ask that otherwise settles is a result line, and the usual
exit code follows from the rest:

```text
  ⊘ declined    github   paused in acme · https://api.passbroker.io/problems/provider-paused
```

A wrong number picked on a push is not a refusal: `✗ the wrong number was picked on
the phone; nothing was granted. Run passbroker start again with the person
watching.` and exit `2`. `serve` prints the same refused line when a revoke carries
a reason (F6), so the session's terminal says why access stopped.

## Exit codes

| Code | Meaning | Commands |
|---|---|---|
| `0` | At least one provider granted or already provided; a sample approved (`try`); or the command did its job | all |
| `1` | No answer: ask expired, broker unreachable, session invalid, or (for `token`) the provider refused a new token | `start`, `try`, `add`, `extend`, `status --wait`, `token`, `config` |
| `2` | The ask settled but nothing was granted (for `try`: denied) | `start`, `try`, `add`, `extend`, `status --wait` |
| `3` | Usage or config error: bad flag, unknown provider, bad `.passbroker.yaml`, a grant past the maximum (decided 2026-12-21, matching triage), a CLI older than the broker accepts (`cli-too-old`) | all |
| `4` | `doctor` found a failure (`[✗]`); warnings alone exit `0` | `doctor` |
| `5` | Refused: the broker won't accept asks for this reason (an organization or member refusal, or every provider asked for paused; F8). Retrying won't help; tell the person (decided 2026-12-10) | `start`, `try`, `add`, `extend`, `status --wait`, `token` |
| `130` | Interrupted (Ctrl-C or `SIGTERM`) | all |

`--json` doesn't change the code.

## Output

- **stdout is for data, stderr is for people.** Human lines (asks, spinners, result
  blocks) go to stderr; `--json` writes one JSON document to stdout and nothing else;
  `token` writes only the token. An agent can always capture stdout safely.
- **`--json`** on `start`, `add`, `extend`, `status`, `end`, `doctor`, `config`, `try`. Keys are
  lowerCamel, fixed order (a golden test locks it, as triage's `TestJSON_KeyOrder`):

  ```json
  {"session": {"name": "brave-otter", "state": "ACTIVE", "organization": "acme",
    "webUrl": "https://app.passbroker.io/acme/sessions/brave-otter"},
   "ask": {"number": "", "userCode": "K7QX-9P2M",
    "approveUrl": "https://app.passbroker.io/a/K7QX9P2M",
    "verificationUri": "https://app.passbroker.io/approve", "state": "APPROVED"},
   "providers": [
    {"provider": "gcp", "result": "GRANTED", "reason": "", "expiresAt": "2026-12-09T14:32:00Z", "next": ""}]}
  ```

  With `--no-wait` the `ask` is present and `providers` shows `PENDING`. With
  `--qr-file`, `ask` adds `"qrFile"`, the absolute path. A refused
  or mismatched ask adds `"endReason"` and `"helpUrl"` to `ask`, and a paused
  provider's entry has `"reason": "PAUSED_BY_ORG"` and its `helpUrl`.
- **`--quiet`** drops everything but errors and the final one-line summary.
- **`--verbose`** adds debug lines on stderr: the broker URL, each call's
  `Passbroker-Request-Id`, the platform detected, and the locale and where it came
  from (Language). Never a token; it goes through `redact` like every other line.
- **Version**: `passbroker 0.3.1+abc1234 (412)`, baked by `-ldflags -X`
  (ghx's `buildinfo`).
- **Errors name the fix**: `gcp not granted; run passbroker add gcp`. An error is
  plain lines on stderr, never a styled block. A bad command line ends with `run
  passbroker <command> --help for usage`, and an unknown help topic with `run
  passbroker help`.
- **An older broker is named under the error**: when a call fails and the broker's
  session/v1 minor is lower than the CLI's, the error and its exit code stand, and
  one line under it reads `this broker speaks session/v1 1.3; this passbroker was
  built for 1.4` ([session-v1.md](session-v1.md) Q17).
- **The terminal is never asked anything**, its colors included: an agent's pty
  often never answers, and the command would stall and leave the question in its
  output. Help is cobra's plain text. A little color is fine only where it's chosen
  without a query. A test runs `--help` and a bad command on a pty that never
  answers.
- **Redaction**: every error and log line goes through a `redact` package (ghx's,
  copied); no token is ever printed except by `token`.

## Language

Decided 2026-12-10, the same model as `nowline` ([lolay/nowline specs/localization.md](https://github.com/lolay/nowline/blob/main/specs/localization.md)).
English, Spanish and French ship together when the hosted service opens to everyone;
until then the CLI is English only, but every human string already goes through the
message bundles.

- **Never translated:** command names, flags, provider ids, help topic names, env var
  names, `--json` keys and enum values, exit codes, problem types, and the session's
  name and codes. Scripts, agents and the plugin depend on them.
- **Translated:** the human lines on stderr (asks, spinners, result blocks, errors
  and their fixes), `--help` text, the `help agents` and `help providers` topics, and
  the man pages.
- **Which language:** `--locale <bcp47>`, then `LC_ALL`, `LC_MESSAGES`, `LANG` in
  POSIX order, then English. A cloud runner usually sets `C.UTF-8` or nothing, so its
  agent reads English; a person in a French terminal reads French. `--verbose` and
  `doctor` print the locale and where it came from.
- **Bundles:** `cli/internal/i18n/messages.en.go` is the full source; `messages.es.go` and
  `messages.fr.go` are full, region-neutral bundles; `es-MX`, `fr-CA` and `fr-FR`
  overlays are allowed and start empty. Every human message has a stable key; CI fails
  if `es` or `fr` misses a key that `en` has.
- **Man pages:** `passbroker man` (mango-cobra) generates `passbroker.1` from the command tree, once per locale
  from that locale's bundle: `man/man1/passbroker.1`, `man/es/man1/passbroker.1`,
  `man/fr/man1/passbroker.1`. A parity test checks each translated page has the same
  sections, commands and flags as the English one. `man -L fr passbroker` finds it.
- **Translation:** machine first pass, then a fluent human review before merge. No
  locale ships on machine output alone.

## Files the CLI owns

| What | Where | Mode |
|---|---|---|
| Config directory | `--config-dir`, else `$PASSBROKER_CONFIG_DIR`, else `$XDG_CONFIG_HOME/passbroker`, else `~/.config/passbroker` on every OS, Windows included (`%USERPROFILE%\.config\passbroker`), the way `gh` does it | `0700` |
| Session key | `<config>/session.key` (ES256, PEM) | `0600` |
| Session | `<config>/session.json`: id, name, broker URL, the device code while the START ask is open, then the refresh token, grants, the tool locations in use | `0600` |
| Manifest | `<config>/written.json`: every file and config key `start`/`add` wrote, with the prior value, so `end` restores exactly | `0600` |
| `serve` | `<config>/serve.pid`, `<config>/serve.sock` (Unix socket; a named pipe on Windows), `<config>/serve.log` | `0600` |
| Account hint | `<config>/last-account`: the approver's account id, kept after `end`, sent as `login_hint` (which takes an account id as well as an email or username) so the next `start` pushes to the same person's phone; `--org` or a different approver replaces it | `0600` |
| Token files | `<config>/tokens/<provider>` (gcloud's `auth/access_token_file` points here) | `0600` |

- **One directory, the `.config` convention** (answered 2026-12-09): session state
  lives beside the rest of the CLI's files in `~/.config/passbroker`, not split into
  XDG state and cache directories, and moves with one flag (`--config-dir`, like
  VS Code's `--user-data-dir` or `CLAUDE_CONFIG_DIR`).
- **Files, not the OS keychain, to start** (Q2, answered 2026-12-09): the target
  machines are ephemeral cloud sessions with no unlocked keychain, the session key
  and refresh token are DPoP-bound and die with the session, and one code path is
  easier to audit. Keychain storage on macOS and Windows desktops is a later option
  for extra security on laptops (roadmap "Later").
- **One session per machine user** (Q3, answered 2026-12-09). No multi-session
  support: the tools' own config (gcloud's active configuration, git's global
  helper, the default AWS profile) is machine-wide, and separating it per session
  needs per-shell environment variables most agent platforms can't set. A second
  `start` names the live session. `--config-dir` is the escape hatch, not a feature.

### Where the tools' config goes

The CLI writes each tool's config where that tool looks by default, honoring the
tool's own environment variable when it's set, and a flag overrides both
(decided 2026-12-21). The flags work on `start` and `add`; the locations used are saved in
`session.json`, so `serve` and `end` need no flags.

| Tool | Flag | Default |
|---|---|---|
| gcloud | `--gcloud-config-dir` | `$CLOUDSDK_CONFIG`, else `~/.config/gcloud` (`%APPDATA%\gcloud` on Windows) |
| AWS CLI and SDKs | `--aws-config-file` | `$AWS_CONFIG_FILE`, else `~/.aws/config` |
| git | `--git-config` | `$GIT_CONFIG_GLOBAL`, else `~/.gitconfig` |
| gh | `--gh-config-dir` | `$GH_CONFIG_DIR`, else `~/.config/gh` |
| kubectl | `--kubeconfig` | the first path in `$KUBECONFIG`, else `~/.kube/config` |
| Azure CLI | `--azure-config-dir` | `$AZURE_CONFIG_DIR`, else `~/.azure` |

- **No user settings file.** Settings come from flags, `.passbroker.yaml` and env vars.

### `.passbroker.yaml` (repo)

```yaml
org: acme               # optional
providers: [gcp, github]
grant: 2h               # optional; default 30m, up to the maximum (`--for`)
```

A request, not a grant. Found in the current directory or the nearest parent
inside the same git repo (decided 2026-12-21; triage reads only the cwd, but an agent's
cwd is often a subdirectory). Unknown keys are a usage error (exit `3`). JSON Schema
published at `schema/passbroker.schema.json`.

### Environment

| Variable | Use |
|---|---|
| `PASSBROKER_URL` | Broker base URL; default `https://api.passbroker.io` |
| `PASSBROKER_CONFIG_DIR` | Same as `--config-dir` |
| `PASSBROKER_CA_FILE` | Extra CA certificates to trust for the broker (the fake broker's self-signed TLS, or a corporate proxy) |
| `PASSBROKER_ACCOUNT` | Same as `--account`: who approves; the account's username (its slug) or email. Set it in the runner's environment so fresh machines get the push |
| `PASSBROKER_ORG` | Same as `--org`: the org's slug (a former slug still works) |
| `NO_COLOR` | No colour |
| `LC_ALL`, `LC_MESSAGES`, `LANG` | The language for human output and help, after `--locale` (see Language) |
| `CLAUDE_CODE_REMOTE`, `CLAUDE_CODE_SESSION_ACCESS_TOKEN`, `GITHUB_ACTIONS`, `ACTIONS_ID_TOKEN_REQUEST_URL`, Codex/Cursor/Copilot markers | Read for detection and attestation |

## `serve`

Headless, started detached by `start` (and by `add` if it died), stopped by `end`,
exits on its own when the last grant ends. Five jobs:

1. **Finish the start.** While the START ask is open, poll session-v1 operation 2
   with the device code from `session.json`, write the tokens there when it settles,
   and tell a waiting `start` or `status --wait` over the socket. So `start --no-wait`
   can exit and `status --wait` picks the wait up; a `serve` restarted mid-ask carries
   on from `session.json`. Ctrl-C in `start` cancels the ask (operation 7's device-code
   path) and stops `serve` (decided 2026-12-16, session-v1 Q3).
2. **Answer** local hooks over its socket (`token`) and the metadata emulators it
   runs on loopback when a provider uses one (GCE metadata for gcp on runners that
   already have a metadata server, AWS container credentials, Azure managed
   identity).
3. **Refresh** token files and caches at the token's `renewAfter`.
4. **Watch** the session's event stream (session-v1 operation 4) with the poll
   fallback, and on a revoke clear the affected hooks within a second, confirm it
   to the broker (operation 11, so the person's screen moves from Revoking to
   Revoked), print the reason, and exit when nothing is left.
5. **Hold the broker's config** (session-v1 operation 12) for the session. `serve`
   fetches it from the broker itself at startup and again when its copy expires,
   and answers the other commands over its socket, so a run of `status`, `add`,
   `extend` and `token` makes no config call of its own. A command with no `serve`
   running (`start` before it launches `serve`, `doctor` or `status` with no
   session) fetches it once for that process. Only `serve` uses the
   security-relevant fields (the stream timings and `failClosedSeconds`), and it
   never takes them from anyone but the broker; the short commands use only
   defaults and pre-checks the broker enforces again anyway.

Fails closed: `failClosedSeconds` (two minutes today) with neither stream nor poll
clears every hook until one comes back.

## Adapters

One package per delivery under `cli/internal/adapter/`, each with `Install(grant)`,
`Refresh(token)`, `Clear()`, and a check for an existing login that tells a
foreign one (declined) from a Passbroker leftover (replaced, F4). Order of
work follows the roadmap:

| Adapter | Providers | Writes |
|---|---|---|
| `tokenfile` | gcp, fake | gcloud `auth/access_token_file` in a Passbroker-named gcloud configuration, `GOOGLE_OAUTH_ACCESS_TOKEN` hint |
| `githelper` | github | `credential.https://github.com.helper` in the global git config, gh `hosts.yml` entry |
| `awsprocess` | aws | a `passbroker` profile with `credential_process`, `AWS_PROFILE` hint |
| `gcemeta` | gcp on runners with a metadata server | `GCE_METADATA_HOST` |
| `azuremi`, `azd` | azure | managed-identity emulator, `AZD_AUTH_ENDPOINT` |
| `databricks` | databricks | `DATABRICKS_METADATA_SERVICE_URL` |
| `kubeexec` | kubernetes | an `exec` user in kubeconfig |

Where a tool reads only env vars, the CLI can't set them in the agent's shell. It
prints the one line to use (`export AWS_PROFILE=passbroker`) and the agent guide
tells the agent to prefix commands with it. Writing a profile and naming it is
preferred over env vars for that reason.

## Agent guide and plugin

The plugin lives in this repo, which is its own marketplace
(`/plugin marketplace add lolay/passbroker`, `/plugin install passbroker@passbroker`):

- **Skill** `skills/passbroker/SKILL.md`: the agent guide, the same text as
  `passbroker help agents`. Status first; `start` or `add` with `--no-wait`; relay
  the approve link (or the number, on a push) or call the connector's `approve`; when
  the harness can show the person an image, pass `--qr-file` and show that PNG
  beside the link, never in place of it; `status --wait`; use what was
  granted and say what was declined; `add` instead of working around a missing
  grant; for a long unattended run, ask for the whole length up front with `--for`
  (up to 36 hours), then `extend` before it runs out; on exit `5` stop asking, tell
  the person the printed reason and link, and don't retry with another command or account; never
  print or commit a token.
- **Hooks** `hooks/hooks.json`: `SessionStart` (is `passbroker` installed, is a
  session live); `PostToolUse` on Bash (spot a
  credentials failure from gcloud, aws, az, kubectl or gh and suggest
  `passbroker add <provider>`); `SessionEnd` (`passbroker end`).

## Distribution

ghx's release design ([ghx specs/releasing.md](https://github.com/lolay/ghx/blob/main/specs/releasing.md)),
as [releasing.md](releasing.md) describes it:

- `version.txt` holds the last release; `.changelog/` fragments; a `Release`
  workflow (`workflow_dispatch`, `level`) bumps, tags and pushes with
  `RELEASE_TAG_PAT`; a `Publish` workflow on the tag runs GoReleaser, then
  `scripts/publish-formula.sh` into `lolay/homebrew-tap` (`Formula/passbroker.rb`)
  and `scripts/publish-scoop.sh` into `lolay/scoop-bucket` (`bucket/passbroker.json`),
  each with its own fine-grained token (`HOMEBREW_TAP_TOKEN`, `SCOOP_BUCKET_TOKEN`),
  remote pushes last. `Publish` then installs from both on macOS and Windows runners
  and checks `passbroker --version`.
- GoReleaser v2: darwin, linux, windows × amd64, arm64, `CGO_ENABLED=0`,
  `-trimpath`; `tar.gz` (zip on Windows) with the binary, the man pages for every
  locale (English in `man/man1/`, the others in `man/<locale>/man1/`, installed by
  the Homebrew formula and the `.deb` under `share/man/`), `LICENSE`,
  `README.md`; `checksums.txt`; GitHub Releases on `lolay/passbroker`.
- Install: `brew install lolay/tap/passbroker`, `scoop bucket add lolay
  https://github.com/lolay/scoop-bucket` then `scoop install lolay/passbroker`,
  `go install github.com/lolay/passbroker/cli/cmd/passbroker@latest` (Go 1.27 or later,
  the floor in `go.mod`; releases after v0.1.0), or the release archive.
- First release: `checksums.txt` only. Required in the CLI's launchable bar
  (roadmap m8, Q1): cosign signatures, SBOMs, Developer ID notarization for macOS and
  Authenticode for Windows.
- Also in m8: `.deb`/`.rpm` at `pkg.passbroker.io`; floating `v0`/`v0.N` tags if an
  action needs them.

## Stack

Go (pinned in `.go-version` to the latest patch of the line triage and ghx use), cobra (no styled help; `mango-cobra` for the man page), `log/slog`, testify, pterm's
`AreaPrinter` for the live area, go-pretty tables (`StyleLight`), `goccy/go-yaml`,
`oapi-codegen` types for session/v1, golangci-lint v2
with gosec, `govulncheck` blocking; for the contract, Redocly lint (Node, a build
tool only) and `oasdiff breaking`. Layout, one `go.mod` at the root:
`cli/cmd/passbroker` and `cli/internal/{cli,config,platform,session,broker,watch,serve,adapter/*,redact}`;
`api/contract/`, `api/fake/cmd/fakebroker`, `api/internal/fakebroker` and
`api/conformance/`; `internal/{broker/gen,buildinfo}`, which both use; and
`skills/`, `hooks/`, `.claude-plugin/`, `man/`.
Tests: fakes over mocks; golden files for every flow above; fake provider binaries
on `PATH` for adapter tests; the fake broker for everything that talks to a broker
([fake-broker.md](fake-broker.md), Q2, on running it in-process).

**Makefile.** The standard core verbs (`help`, `init`, `doctor`, `build`, `lint`, `test`, `ci`, ...), split only where a target
does something the core verb can't:

| Target | Does |
|---|---|
| `build` | `go build -o bin/ ./cli/cmd/... ./api/fake/cmd/...`, stamped with the build version ([Output](#output)): `bin/passbroker` and `bin/fakebroker` in one compile |
| `vuln` | `govulncheck ./...`, part of `ci` |
| `generate` | writes the session/v1 Go types (`internal/broker/gen`) from [`api/contract/session-v1.yaml`](../api/contract/session-v1.yaml), in the `##@ Contract` section |
| `generate-check`, `openapi-lint`, `openapi-compat` | the types are current, the document lints clean, `compat.yaml` matches its version; part of `lint` |
| `openapi-breaking` | `oasdiff breaking` against the last release tag, part of `ci` |
| `man` | `build`, then writes `man/man1/passbroker.1`, dated by the commit |
| `snapshot`, `release-check` | goreleaser's dry run into `dist/`, and its config check with the changelog fragments' ([releasing.md](releasing.md)) |
| `fake-run` | `build`, then serves the fake on `127.0.0.1:8787` with `FAKE_ARGS`, in its own `##@ Fake broker` section ([fake-broker.md](fake-broker.md)) |

No per-binary build or test targets: it's one Go module, both binaries compile
together in about the time of one, and the CLI's tests use the fake
([fake-broker.md](fake-broker.md), Q2).
`fake-run` earns its place because it's a long-running server with defaults to
remember; running the CLI is just `bin/passbroker`. A target gets added when
something needs one binary alone and `build` won't do.

## Open questions

- **Q1. Signing at first release.** (a) Checksums only at first release; cosign,
  SBOM and notarization at the launch milestone (Recommended): the solo standard
  defers build hardening until a trigger, and a security buyer asking is that
  trigger, which launch is. (b) Sign from the first release: a credential tool
  that asks for trust should show it on day one, at the cost of Apple and Azure
  signing setup now. Answered: (a), 2026-12-10: checksums at first release; cosign
  signatures, SBOMs, Developer ID notarization and Authenticode are required in the
  CLI's launchable bar (roadmap "The launchable bar").
- **Q2. Keychain for laptop use.** (a) Files with `0600` everywhere for now
  (Recommended). (b) OS keychain on macOS and Windows desktops, files on headless
  Linux. Answered: (a) to start, 2026-12-09; (b) later as extra security for laptops,
  which aren't the primary use.
- **Q3. Several sessions on one machine.** (a) One per state directory, the plugin
  sets it per Claude Code session (Recommended). (b) Sessions keyed by the current
  git worktree automatically. Answered 2026-12-09: neither; one session per machine
  user, with `--config-dir` to move the directory.
- **Q4. The longest `--for`.** (a) 36 hours on Free and Pro, the organization's
  policy on Enterprise, a `local` session the same; past that, `extend`
  (Recommended). (b) 24 hours, as the design notes had it. Answered: (a), decided by
  the Owner 2026-12-21 ([session-v1.md](session-v1.md) Q8).
- **Q5. A QR an agent can show.** In an agent stdout isn't a terminal, so no inline
  QR. (a) A QR image as a PNG file the agent shows beside the link (Recommended).
  (b) The broker serves the image at a URL to embed, which many chats won't load.
  (c) The link only. Answered: (a), decided by the Owner 2026-12-24, behind
  `--qr-file` so a person at a terminal keeps the inline QR by default; the hosted
  connector's `approve` returns the same QR as an MCP image.
