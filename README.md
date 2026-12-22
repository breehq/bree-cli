# bree-cli

`bree`, Bree's command-line interface, for people and for their agents.

It's part of [Bree](https://github.com/breehq/bree). The vision, architecture
and decisions live in the home repo, and this repo is cloned into it as `cli/`
by `bin/bootstrap`.

Bree is agent-first and CLI first
([ADR 0010](https://github.com/breehq/bree/blob/main/docs/decisions/0010-cli-first.md)):
every capability is a function of [`bree-core`](https://github.com/breehq/bree-core)'s
public API and MCP, and the CLI can do it before any web UI can, from
installing Bree to talking with it. The CLI is an ordinary client of that
API, signed in as a person like any other. It has no database access, no
admin back door and no endpoints of its own: when it needs something, the API
gets it. So anything you can do here, your own agents can do too, and every
command takes `--json` for them.

It's a single static Go binary, and the only credential it ever holds is your
own Bree token.

The target design is [docs/design.md](docs/design.md).

## Install

On macOS or Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/breehq/bree-cli/main/install.sh | sh
```

It installs the latest release to `~/.local/bin` after checking its checksum
(`BREE_VERSION=v0.1.0` picks a release, `BREE_BIN_DIR` the directory). Each
[release](https://github.com/breehq/bree-cli/releases) also has archives for
Windows, a `checksums.txt`, and build provenance you can check with
`gh attestation verify <archive> --repo breehq/bree-cli`.

A tag `v*` publishes a release.

## Build and test

Go 1.26 or later.

```bash
CGO_ENABLED=0 go build ./cmd/bree
./bree version
go test ./...
```

## Setting up a Bree install

A fresh server logs a one-time setup code. Then:

```bash
bree auth signup --server https://bree.example.com --setup-code BCDF-GHJK-LMNP
bree orgs create --name "Acme" --slug acme
bree invites create --email teammate@example.com              # prints their link
bree invites create --email teammate@example.com --slack @lee  # or Bree sends it in Slack
```

The teammate opens the link, signs in with an account that has verified that
email, and joins. From a terminal instead:

```bash
bree auth signup --server https://bree.example.com
bree invites accept
```

Bree's tasks work in the organization's repositories. A repository defines the
workspace its tasks run in, in `.bree/environments/<name>.yml`; one without
definitions gets a generic workspace. Check definitions before you push them,
and build one ahead of time if you like:

```bash
bree environments validate
bree git repos build acme/api    # streams the build; tasks would build it anyway
bree git repos build acme/api --rerun seed    # run a step again instead of using its result
bree environments tool-caches     # incremental caches; evict <name> starts one afresh
```

Tasks then start with the environment's services running and its warm stage
done, for example a seeded database.

Give the organization model access, and wait for it to be ready:

```bash
bree secrets set anthropic       # paste an API key, or a token from `claude setup-token`
bree orgs show --wait
```

Then talk to Bree:

```bash
bree conversations new --message "what can you do?"
bree conversations say <id> "please bump our dependencies"
bree tasks watch <task id>       # follow the work it hands off
bree tasks say <task id> "use the latest minor versions only"
```

Or start tasks yourself, or from your own agent, without a conversation. Each
waits until the task agent's work ends; `--no-wait` returns at once:

```bash
bree tasks start acme/api --pr 42 "address the review comments"
bree tasks list --repo acme/api --open
bree tasks say <task id> "skip the flaky test"   # steers the work in progress
bree tasks stop <task id>                        # stops it; the task stays open
bree tasks watch <task id> --until-idle          # waits for its work in progress to end
bree activity                                    # follow the organization live (owners)
bree tasks show <task id>                        # its runs, and every message's fate
bree tasks environment <task id>                 # its build, and whether its branch defines a newer one
```

`bree tasks start` won't start a task on a branch that tasks you can see
already work on: it lists them (exit 7) so you can continue one, or start
anyway with `--new`.

Connect a product of yours, so the people signed in to it can talk with Bree
inside it:

```bash
bree apps add crm --jwks-url https://crm.example.com/jwks.json \
  --mcp-url https://crm.example.com/mcp --tool get_record,add_note --no-ask get_record
bree apps show crm       # which tools ask, run without asking, or run with nobody present
bree apps disable crm    # its access ends at once
```

Give the agent people talk with another job, from a directory holding
`profile.toml`, `instructions.md` and `procedures/<name>/SKILL.md`:

```bash
bree profiles push profiles/support       # publishes a version
bree profiles try support --version 1 --cases cases.json
bree profiles activate support 1
bree conversations new --agent-profile support --message "where's my refund?"
```

Signing in opens a browser where you approve the CLI. With no display (SSH, CI,
containers) it prints the link instead. Add `--json` to any command for
machine-readable output; sign-in then streams `authorize` and `logged_in` events.

Credentials go in the OS keychain, or a 0600 file under `~/.config/bree/`
where there's none. `BREE_TOKEN` overrides both. `BREE_SERVER` sends one run's
requests to another URL for the same core, such as a proxy in front of its
nodes, with the profile's credentials.
