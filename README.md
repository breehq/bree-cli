# bree-cli

Bree's command-line interface.

Part of [Bree](https://github.com/benjaminwood/bree). The vision, architecture and decisions live in the home repo, and this repo is cloned into it as `cli/` by `bin/bootstrap`.

The target design is [docs/design.md](docs/design.md).

## Build and test

Go 1.26 or later (`nix develop` provides it).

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
bree invites create --email teammate@example.com
```

The teammate runs:

```bash
bree auth signup --server https://bree.example.com
bree invites accept
```

A new organization has one environment, `default`: the kind of workspace Bree's
tasks run in. Add more with `bree environments create <name>`.

An environment can be built from a definition in your project's
`.bree/environments/<name>.yml`, from the files on disk, committed or not:

```bash
bree environments validate
bree environments build <name>   # uploads only what's new, then streams the build
```

When it's ready, tasks in that environment start with its services running
and its warm stage done, for example a seeded database.

Give the organization model access, and wait for it to be ready:

```bash
bree models set anthropic        # paste an API key, or a token from `claude setup-token`
bree orgs show --wait
```

Then talk to Bree:

```bash
bree conversations new --message "what can you do?"
bree conversations say <id> "please bump our dependencies"
bree tasks watch <task id>       # follow the work she hands off
bree tasks say <task id> "use the latest minor versions only"
```

Signing in opens a browser where you approve the CLI. With no display (SSH, CI,
containers) it prints the link instead. Add `--json` to any command for
machine-readable output; sign-in then streams `authorize` and `logged_in` events.

Credentials go in the OS keychain, or a 0600 file under `~/.config/bree/`
where there's none. `BREE_TOKEN` overrides both.
