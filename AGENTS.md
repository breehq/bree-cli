# AGENTS.md: bree-cli

Bree's command-line interface, and its first human interface ([ADR 0010](https://github.com/breehq/bree/blob/main/docs/decisions/0010-cli-first.md)): setup, onboarding, configuration and day-to-day use.

## Read first

This repo is one project of Bree. The rules that apply to every Bree repo are in the home repo:

- `../AGENTS.md` when this repo is checked out inside the home repo, or [breehq/bree/AGENTS.md](https://github.com/breehq/bree/blob/main/AGENTS.md)
- [docs/architecture.md](https://github.com/breehq/bree/blob/main/docs/architecture.md) and [docs/decisions/](https://github.com/breehq/bree/tree/main/docs/decisions)

## Scope

A client of the core's public API, authenticated as a principal like any other client. No database access, no admin backdoor, no endpoints of its own: if the CLI needs something, the API gets it. Usable by people and by agents alike. Never holds a credential other than the user's own Bree token.

Go, built as a single static binary.

## Working here

- `nix develop` gives the toolchain, or use Go 1.26+. Builds are static: `CGO_ENABLED=0`.
- `go build ./cmd/bree`, `go test ./...`, `go vet ./...`. Before committing: `CGO_ENABLED=1 go test -race ./...` (the race detector needs cgo; the binary doesn't).
- Tests run the command tree in-process against a fake core (`internal/cli/cli_test.go`). The keychain is mocked there. Try real flows against a dev core: see the README.
- [docs/design.md](docs/design.md) is the target design. Build a piece when the work in hand needs it, and mark it **Built** in the same change. Don't build ahead of need.

## Status

From a fresh install to talking with Bree, all from the CLI: `auth`, `profile`, `orgs` (with `show --wait` and `retry`), `members`, `invites`, `environments validate`, `git` (connections, repositories, push rules and builds), `slack` (the app, connecting a workspace, linking an account), `secrets` (model credentials and the organization's own, with grants, and `builds approve`), `network` (baseline rules, ceilings, agents' requests and a task's effective policy, ADR 0033), `mcp` (registered MCP servers and linking your account at one, ADR 0018), `apps` (connected apps and the tools each may use, ADR 0039), `profiles` (agent profiles: publishing, activating and trying them, ADR 0040), `tools policy` (which tools agents may call, and which need approval), `approvals` (tool calls, network requests and extension versions waiting on a decision), `extensions` and `events` (ADR 0030), `conversations` and `tasks`. See the statuses in [docs/design.md](docs/design.md).
