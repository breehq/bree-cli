# bree-cli

Bree's command-line interface.

Part of [Bree](https://github.com/benjaminwood/bree). The vision, architecture and decisions live in the home repo, and this repo is cloned into it as `cli/` by `bin/bootstrap`.

## Build and test

Go 1.26 or later (`nix develop` provides it).

```bash
go build ./cmd/bree
./bree version
go test ./...
```
