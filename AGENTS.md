# Working in this repo

Run `make check` before you push. It runs gofmt, `go vet`, golangci-lint, deadcode, and the tests with the race detector. CI runs the same target, so a green local run means a green CI run.

To prove the running bot and not only the code, use the `verify-lastfm-bot` skill in `.claude/skills/verify-lastfm-bot`. Its `verify.sh config-check` needs no Discord. Its other commands need a test bot in `.env`.

## Rules a tool enforces

Do not restate these rules in prose. Read the failure message and fix what it names.

- Import boundaries: `depguard` in `.golangci.yml`. Each message says where the import belongs.
- Unreachable functions: `make deadcode`.
- Digest output: golden files in `internal/digest/testdata`. If you change the output on purpose, run `make golden` and review the JSON diff.
- Decoders and message splitting: fuzz targets named `Fuzz*`. Their seeds run in `make check`. Run `make fuzz` after you change a decoder, `Escape`, or `Messages`.

## Before you add a rule here

Ask whether a tool can check the rule. A boundary goes in `depguard`. An output shape goes in a golden file. A property that holds for every input goes in a fuzz target. Write a rule in this file only when it needs judgment.

## Judgment calls

- A new listening service implements `listens.Source` in its own package under `internal/`. `main.go` adds the service to `listens.Sources`. The digest and the bot do not change.
- One user's failure must not stop the digest for the other users. Report the failure in that user's embed.
- Test through the package's exported API with a fake server or a fake `listens.Source`. Do not assert on private helpers.
- Escape text that comes from a listening service with `digest.Escape` before you put it in a Discord message.
