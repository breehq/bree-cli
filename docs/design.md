# bree-cli design

This is the target design for the CLI. We build it piece by piece, each piece alongside the work that first needs it, so each decision has a status:

- **Planned:** agreed, not built.
- **Built:** in the CLI, with tests.
- **Partly built:** what's missing is named.

When something is built, update its status here in the same change. If a decision turns out wrong, change it here first and say why in the commit message.

Where a decision needs something from the core, it's listed again under [What the core provides](#what-the-core-provides).

## Principles

- **The CLI is Bree's first human interface** ([ADR 0010](https://github.com/breehq/bree/blob/main/docs/decisions/0010-cli-first.md)). Anything a future web UI could do, the CLI does first.
- **It uses the public API only,** authenticated as a principal like any other client. It gets no special endpoints and no backdoor.
- **It's for people and for agents equally.** Every prompt can be answered with a flag, every command has machine-readable output, and every outcome has a stable exit code.
- **Fail closed and say how to fix it.** A refusal names the exact command that fixes it.

## Sign-in

| # | Decision | Status |
|---|---|---|
| A1 | **Browser sign-in uses the OAuth device authorization grant (RFC 8628).** The CLI prints a short user code and a URL, tries to open the browser, and waits. There's no local callback server, so it works over SSH, in containers and from an agent's shell. | Built |
| A2 | **The CLI waits by long-polling.** Each token request asks the server to hold the request open for up to 25 s and answer as soon as the person decides. If the server doesn't hold, the CLI falls back to polling at the normal interval. It handles `authorization_pending`, `slow_down` (which permanently adds 5 s to the interval), `access_denied` and `expired_token`. A dropped connection just means it polls again. The HTTP timeout is the hold time plus 15 s. | Built |
| A3 | **The deadline is the device code's `expires_in`.** Ctrl-C cancels and exits 130. A denied sign-in and an expired one each have their own error code. | Built |
| A4 | **The approval page names the client,** as "`bree <version> on <hostname>`". The same label appears on the token in the person's token list, where they can revoke it. | Built |
| A5 | **Least privilege at sign-in.** A plain sign-in grants read access, and flags ask for more (for example `--setup`, `--write`). When a command needs more, its error names the exact sign-in command to run. Scopes map to what the principal may do. | Built |
| A6 | **Signing up is a variant of signing in.** `bree auth signup` runs the same device flow, and the browser page starts with signup. A new person goes from nothing to signed in with one command. | Built |
| A7 | **On a fresh self-hosted install, the first signup proves it may create the first organization.** The server prints a one-time setup code when it starts with no organizations, and the first signup must present it. | Built |
| A8 | **With `--json`, sign-in streams NDJSON events:** first `{"v":1,"event":"authorize","url":…,"user_code":…,"browser_opened":…}`, then `{"v":1,"event":"logged_in",…}`. An agent runs it in the background, passes the URL to a person, and waits for the second line. | Built |
| A9 | **Whether to open a browser depends on the environment, not on whether there's a terminal.** Never in CI, over SSH, without a display, or when opted out (`--no-browser`, or an env var). `$BROWSER` wins when set; `wslview` is used under WSL. The browser is detached, with its stdio pointed at `/dev/null`, so it can't hold an agent's pipe open. | Built |
| A10 | **Connecting Slack, GitHub or Linear works like sign-in.** These are OAuth installs that need a person's consent. The CLI prints the URL, opens the browser (A9), and waits on a held request until the connection exists, with `--json` events as in A8. | **Partly built:** `bree slack connect` and `bree slack link` print and open the URL; the held request isn't built. |

## Credentials

| # | Decision | Status |
|---|---|---|
| C1 | **Tokens live in the OS keychain:** macOS Keychain, Linux Secret Service or Windows Credential Manager. Storing a token in a 0600 file is opt-in on machines that have a keychain, and automatic only where there's no keychain, with a warning. | Built |
| C2 | **Lookup order:** env var, then keychain, then file. A token from the env var is never written to disk. `bree auth status` says which source was used. | Built |
| C3 | **Named profiles, one per server and organization pair.** `bree profile use <name>` switches between them. Signing in never changes the current profile silently, and signing out never picks a new current profile on its own. The server choice comes from `--profile`, then an env var, then the current profile. A bare loopback host defaults to `http`; anything else is `https`. | Built |
| C4 | **Access tokens are short-lived and come with refresh tokens.** The server enforces expiry and can revoke either token. A refresh that fails means signing in again, and the error says so. | Built |
| C5 | **Signing out revokes the token on the server, then deletes it locally.** It refuses when the token came from the env var. If the revoke fails, it still signs out locally and says how to revoke the token by hand. It supports `--dry-run`. | Built |
| C6 | **Non-interactive auth is a token in the env var.** `bree auth login --with-token` reads the token from stdin, never from an argument, and checks it against the server before saving it. | Planned |

## Onboarding

| # | Decision | Status |
|---|---|---|
| O1 | **Onboarding has no wizard and no prompts by default.** It's a documented chain of small commands, each driven entirely by flags, so a person or an agent can run any step on its own or resume partway through. | Built |
| O2 | **An optional `bree init` for people.** It's interactive, but it only calls the same commands as O1, and it prints each one as it goes. | Planned |
| O3 | **Commands that create things are idempotent by name.** Running one again with the same name returns the existing resource, with `result: created\|unchanged`. | Built |
| O4 | **Defaults come from context.** The organization comes from `--org`, then an env var, then the profile, then "your only organization". With several, the error lists them. The repository defaults to the current checkout's origin. | Partly built: org resolution; the repository default comes with repository commands |
| O5 | **Secrets are never printed to a terminal.** A command that produces a secret needs a destination: `--stdout` (refused when stdout is a terminal), `--output <file>` (a new 0600 file, never overwritten), or a target that takes it on stdin. If delivery fails after the server created the secret, the error names its id so it can be revoked. | Partly built: secrets go in on stdin, hidden at a terminal; no command produces one yet |

## Commands and configuration

| # | Decision | Status |
|---|---|---|
| S1 | **Cobra, with noun-then-verb commands** (`bree tasks watch`, `bree auth login`). The CLI prints usage and errors itself, not through cobra. | Built |
| S2 | **Shell completion** for bash, zsh, fish and PowerShell. | Built |
| S3 | **Global flags:** `--profile`, `--org`, `--json`. Everything else belongs to its command. | Built |
| S4 | **Configuration is one TOML file,** at a location an env var can override. It's written atomically (a temp file, then a rename), and older formats are migrated on read. Precedence: flag, then env var, then config file, then default. | Built |
| S5 | **Deprecated flags stay, hidden,** and print a note when used. | Planned |

## Output and errors

| # | Decision | Status |
|---|---|---|
| R1 | **JSON when piped, tables or text on a terminal,** with `--json` to force JSON. Streams use NDJSON (`--format ndjson\|pretty`). Color appears only in pretty output. There are no spinners: long waits print heartbeat lines, on stderr for people and as `heartbeat` events in NDJSON. | Partly built: JSON when piped, tables, heartbeats; `--format ndjson` comes with streaming commands |
| R2 | **Versioned JSON envelopes.** A single resource is `{"v":1,"<key>":…}`. A list is `{"v":1,"<key>":[…],"next_cursor":…}`. A change is `{…,"result":"created\|unchanged\|deleted","dry_run":bool}`. An event is `{"v":1,"event":…}`. | Built |
| R3 | **Stable error codes map to a fixed set of exit codes.** In JSON mode the error is also written to stdout as `{"v":1,"error":"<code>","message":…}`, capped at 512 bytes, and stderr always gets `Error: …`. The server's error codes pass through unchanged. The exit codes are below. | Built |
| R4 | **Panics become `internal_error`** (exit 9) with a "this is a bug" message. | Built |
| R5 | **Known secrets are masked in all output.** Tokens are registered with the redactor as they're loaded, and every output and error path masks them. | Built |

Exit codes (R3):

| Code | Meaning |
|---|---|
| 0 | OK |
| 1 | The operation failed |
| 3 | Not found |
| 4 | Retryable: network, rate limit or server unavailable |
| 5 | Usage error |
| 6 | Forbidden |
| 7 | Waiting on human approval |
| 8 | Timed out |
| 9 | Internal error, a bug |
| 10 | Not signed in, or the session expired or was revoked |
| 130 | Interrupted |

## API client

| # | Decision | Status |
|---|---|---|
| P1 | **The client is generated from the core's OpenAPI spec,** which is the contract. The core owns the spec. A contract test fails when they drift. | Planned. Until then a thin hand-written client in `internal/api` |
| P2 | **Retries.** Only GETs and writes with an `Idempotency-Key` are retried: at most 3 attempts, with exponential backoff and ±20% jitter, on network errors, 429, 502, 503 and 504. `Retry-After` is honoured up to 10 s. Retries never run past the command's deadline, and the error reports how many attempts were made. | Partly built: GETs only, until the core accepts idempotency keys (P3) |
| P3 | **Every write sends an `Idempotency-Key`,** one per run and reused across that run's retries. `--idempotency-key` reuses a key across runs. | Planned |
| P4 | **Timeouts:** 30 s per request by default, and `--timeout` for the whole command, which exits 8. | Partly built: per-request timeouts; `--timeout` not yet |
| P5 | **Version headers.** Every request sends `User-Agent: bree-cli/<version> (<os>/<arch>)`. The server sends the minimum CLI version it supports and the latest one it knows of. Below the minimum, the CLI refuses to run and says how to upgrade. | Built |
| P6 | **Fields added in newer servers are optional,** so an older server simply leaves them out. | Built |
| P7 | **Streams use the core's NDJSON long-poll** (`after` cursor plus `wait`). It passes through proxies. Revisit websockets only if streaming needs them. | Built |

## Environments and builds

ADRs 0016 and 0019 in the home repo: environments are defined in a repository's `.bree/`, and builds run from commits the core fetches. The CLI never uploads files.

| # | Decision | Status |
|---|---|---|
| B1 | **Validation is the builder's parser, through the API.** `bree environments validate` reads `.bree/environments/` from the nearest directory with a `.bree` directory, from `--dir` up, and never parses definitions itself. | Built |
| B2 | **Owners can build ahead of time:** `bree git repos build <repo> [--ref] [--environment]`. Tasks build what they need when they start. | Built |
| B3 | **A build streams its events** as it runs: steps (running, cached, done, failed), logs, the warm stage, then the build. With `--json` they're NDJSON events named `build.<event>`. | Built |
| B4 | **Following a build is separate from starting it.** A dropped connection doesn't stop the build; `bree git repos builds <repo>` shows it, and a command to reattach to its events comes with the core's support for it. | Partly built: listing; reattaching not yet |

## Tasks

ADRs 0019 and 0020 in the home repo: a task works in one repository, and people and their own agents start and steer tasks directly. An agent using the CLI is the person who signed it in.

| # | Decision | Status |
|---|---|---|
| T1 | **`bree tasks start <repo> <instructions>`** starts a task without a conversation: `--base` or `--pr` for where, `--environment` when the repository defines several. | Built |
| T2 | **Existing work comes first.** When tasks the person can see already work on the branch, `start` lists them and exits 7; `--new` starts one anyway. | Built |
| T3 | **Commands that send work wait for it.** `start` and `say` follow the task until the run that took the message in ends, exiting non-zero if the message didn't reach the agent or the run failed. `--no-wait` returns at once. | Built |
| T4 | **Steering is a message.** `say` reaches the agent while it works; `stop` ends the work in progress and keeps the task, `cancel` closes it. | Built |
| T5 | **A task's history is visible.** `show` lists its recent runs and messages: who sent each, directly or from a conversation, whether the agent took it in, in which run, and why it failed if it did. | Built |
| T6 | **Attach and wait.** `watch --until-idle` follows a task's work in progress from now and returns when it ends, at once if there's none, so an agent can wait on a task it didn't start. | Built |
| T7 | **`bree tasks environment <id>`** shows the build the task's workspace runs, whether its branch now defines the same environment, and the builds its agent asked for (ADR 0022). Moving stays the agent's call: `bree tasks say` asks it to. | Built |
| T8 | **Waiting is shown, not silent.** While a task's build runs, `start` and `watch` show its current step on one line that updates, then that the workspace is being set up, until the agent's first event replaces it. In JSON they add the build's events as `build.*`, as `git repos build` does. | Built |
| T9 | **Expiry is visible and set by owners** (ADR 0032). `show` says when and why a task expired; `say` to one fails with what happened and how to carry on. `bree tasks settings` shows when tasks expire, and `settings set --after-pr-closed 1d --after-inactive 14d` changes it, in whole hours or days. | Built |

## Extensions

ADR 0030 in the home repo: extensions are code an organization installs, and an owner approves the exact permissions of each version.

| # | Decision | Status |
|---|---|---|
| E1 | **Permissions are shown as the core words them,** never from strings the extension supplies: `bree extensions show` and `register` print the core's area and detail lines. | Built |
| E2 | **Registering asks before approving.** `bree extensions register <url>` lists the version's permissions, marks the new ones, and asks at a terminal; `--yes` approves, and without a terminal the version stays pending and the command exits 7. The worker's secret comes from `--secret`, `$BREE_WORKER_SECRET` or a hidden prompt, and is never printed. | Built |
| E3 | **Workflow instances are debuggable from the CLI.** `bree extensions workflow-instances` filters by status and type; `workflow-instance` shows state and recent deliveries with their calls and errors; `unpark` retries or `--skip`s the failed delivery. | Built |
| E4 | **Authors find events from the CLI.** `bree events types` lists what the organization receives; `bree events samples <source> <type>` shows redacted samples and the paths in their payloads. | Built |
| E5 | **Retention is visible and set by owners.** `bree extensions show` lists workflow instances by status, their state size, the largest and the one idle longest, each type's idle period and whether the extension declared it, and the limits with how much is used, warning at 80% and saying when one is reached. `bree extensions settings set --idle-expiry 45d` changes the organization's idle period, `limits <name> --max-workflow-instances N --max-state 200MB` the ceilings (binary units), and `prune <name> --idle-over 30d` marks long-idle workflow instances done after confirming, or with `--yes`. | Built |

## Network

ADR 0033 in the home repo: which hosts agents' sandboxes may reach.

| # | Decision | Status |
|---|---|---|
| N1 | **One command group, `bree network`,** for the organization's baseline rules, presets, ceiling, member ceiling and agents' requests. Settings that are lists of host patterns change by `add` and `remove`; the CLI reads the list, edits it and sends it whole. | Built |
| N2 | **`*` needs `--open`,** and every command that leaves `*` in place prints a warning on stderr. | Built |
| N3 | **Refusals are visible.** `bree network effective <task>` lists each rule of the task's sandbox with why it applies, what a source with precedence already allowed, and the environment requests the ceiling left out: the sandbox only sees names that don't resolve. | Built |

## Tools and approvals

ADR 0018 in the home repo: agents get every tool through the core's tool gateway, which proxies MCP servers the organization registers.

| # | Decision | Status |
|---|---|---|
| M1 | **`bree mcp` manages registered MCP servers:** `add` and `update` take the URL, how it authenticates (none, an organization secret in a header, or each person's own account), and which agent kinds get its tools. A client secret comes from stdin, never an argument. `show` prints the namespaced tools, protocol version, last error and, for person auth, whether you're linked. | Built |
| M2 | **Linking your account at a server works like `bree auth link`:** `bree mcp link` opens the core's link URL in the browser (A9), with a `link` event in JSON; `unlink` forgets it. | Built |
| M3 | **`bree tools policy` shows and changes the tool policy:** the organization's switch, each server's switch, and rules with their specificity and conditions. `check` evaluates a call in a context and names what decided it. The help explains precedence: the most specific rule wins, deny beats ask beats allow on ties, and unmatched tools follow the server's switch, then the organization's. | Built |
| M4 | **One list for decisions:** `bree approvals` lists, shows and decides tool-call asks, network requests and extension versions. `show` gives what was asked, what the agent was doing, who may decide and the options you have. `bree network requests` and `bree extensions approve` stay for their own kinds. | Built |

## Connected apps

ADR 0039 in the home repo: an app vouches for its own people, and Bree talks with them inside it.

| # | Decision | Status |
|---|---|---|
| K1 | **`bree apps` manages connected apps:** `add` and `update` take the public keys (a URL or a file), the MCP server and the agent profiles it may name (`--agent-profile`, since `--profile` picks the CLI's own); `add` also takes the tools, which run without asking and which with nobody present, and `access set` changes those. `enable` and `disable` as for network requests; there's no `remove`, since names are never reused. Email linking is set by `update --link-email-domain`, and `""` clears a list. | Built |
| K2 | **`bree apps access` turns an app on or off in the organization,** with `set` and `off`, and `set` replaces all three tool lists. | Built |
| K3 | **What an app may do reads at a glance:** `show` lists which tools ask, run without asking, and run with nobody present. | Built |
| K4 | **Withheld text is said, not left blank:** an owner's view of an approval from an app's conversation says its text is withheld. | Built |

## Agent profiles

ADR 0040 in the home repo: a profile says what a front agent is for and how it works, and grants it nothing.

| # | Decision | Status |
|---|---|---|
| F1 | **A profile is a directory, sent whole:** `profile.toml` (name, display_name, tools, model, delegates), `instructions.md` and `procedures/<name>/SKILL.md`. `bree profiles push` refuses unknown keys, other files among the procedures and any symlink, and leaves the limits to the core. | Built |
| F2 | **Publishing and activating are apart.** `push` makes a version; `activate` (or `push --activate`) makes it live, with `--move-open` for open conversations, and `withdraw` takes one back. An agent's request to activate one is decided with `bree approvals`. | Built |
| F3 | **Code chooses a conversation's profile:** `bree profiles default` and `channel` for the organization, `conversations new --agent-profile` and `--version` for one conversation (`--profile` picks the CLI's own). `addition` adds to an app's profile. | Built |
| F4 | **A version is tried before it's live.** `bree profiles try` runs saved cases and shows each answer beside the active version's, offering only the tools named with `--tool`. An app's profile is tried through the app: `--app` without cases lets it open conversations on that version for an hour. | Built |
| F5 | **What wrote something is shown:** `conversations show` and `activity` give a run's profile and version, and a followed conversation says when a withdrawn version wrote it. | Built |

## Distribution and updates

| # | Decision | Status |
|---|---|---|
| U1 | **Releases come from GoReleaser on a version tag.** They're static binaries (CGO off) for Linux and macOS on amd64 and arm64, and for Windows on amd64, with the version and commit set at build time. Each release has a checksums file, is signed with cosign or GitHub attestations, and is also published to a Homebrew tap. | Planned |
| U2 | **The install script checks the signature and fails closed.** It refuses to install when it can't verify the release, and installs to `/usr/local/bin`, or `~/.local/bin` when that isn't writable. Windows installs from the release or a package manager. | Planned |
| U3 | **No silent self-update.** The CLI learns about new versions from the server's headers (P5), not by contacting a central release feed. It shows a notice at most once a day, only when stdout and stderr are both terminals, and never in CI. An env var opts out. `bree version --json` reports what it knows about updates. `bree upgrade` is optional. | Planned |

## Testing

| # | Decision | Status |
|---|---|---|
| T1 | **Tests run the command tree in-process against `httptest` servers.** They use golden files for pretty and JSON output, plus PTY tests, signal and pipe tests, and `-race`. golangci-lint runs at a pinned version, and CI covers each OS. | Partly built: in-process tests against `httptest`; with `-race`; golden files and PTY tests not yet |
| T2 | **A contract test checks the CLI's own description.** Every command declares its exit codes and events (X1), and stdout stays valid JSON even when a command fails. | Planned |

## Other

| # | Decision | Status |
|---|---|---|
| X1 | **`bree help --json` describes the whole CLI:** every command, argument and flag, with its exit codes, events and annotations (`mutates`, `destructive`, `idempotent`, `secret_flags`, `wait_default`). It's built from command annotations and validated by T2. | Planned |
| X2 | **Human approval for risky actions.** When policy holds an action for approval, the server answers `202` with `result: pending_approval` and an approval URL, and the CLI exits 7. `--wait[=<duration>]` waits on a held request until a person decides. `--dry-run` reports that approval would be needed without asking for it. Some commands are for people only, and agents' tokens can't create tokens. | Planned |
| X3 | **`--dry-run` on every command that changes something,** with the same `result` shape. | Partly built: `auth logout --dry-run` |
| X4 | **`bree doctor`** runs structured checks (ok, warn, fail, skip), each with an error code, a message and the command that fixes it, with JSON output. | Planned |
| X5 | **No telemetry.** `bree feedback` sends a report only when a person runs it. | Built |
| X6 | **No plugin system.** | Built |
| X7 | **Help text is written as prose:** what a credential can and can't do, an example for every command, and every refusal names the command that fixes it. | Built |

## Not adopted

- **A hand-written API client:** see P1.
- **Long-lived tokens without refresh:** see C4.
- **Signing in silently changing the default server:** see C3.
- **Grouping "not signed in" with retryable errors:** it has its own exit code, 10.
- **An install script that only warns when it can't verify:** see U2.
- **Turning off shell completion:** see S2.
- **A large timeout and cleanup framework around `--timeout`:** we start with plain deadlines, and add more only if a real case needs it.
- **Websockets for streams:** see P7.

## What the core provides

These are the core-side pieces the decisions above depend on. They're built in the core, alongside the matching CLI work.

- **Device authorization (A1–A3, A6–A8):** device and token endpoints that support a held poll; a browser page to approve or deny that shows the client's label (A4); and a signup path.
- **First-install bootstrap (A7):** a one-time setup code, printed by the server when it has no organizations and accepted exactly once.
- **Tokens (C4, C5, A4, A5):** short-lived access tokens with refresh tokens, scopes, client labels, a token list per principal, and revoking a token.
- **Connections (A10):** install URLs for Slack, GitHub and Linear, and a held request that returns when the connection exists.
- **API contract (P1, P5, P6, R3):** an OpenAPI spec, stable error codes, and minimum and latest CLI version headers.
- **Idempotency (P3, O3):** `Idempotency-Key` on writes, and create-by-name that returns `created` or `unchanged`.
- **Approvals (X2):** `202 pending_approval` with an approval URL, and a held wait on the decision.
