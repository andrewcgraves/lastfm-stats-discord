# Working in this repo

Run `make check` before you push. It runs gofmt, `go mod tidy`, `go vet`, golangci-lint, deadcode, and the tests with the race detector and a throwaway Postgres. It needs Docker and takes a few seconds. CI runs the same target.

Then use the `verify-lastfm-bot` skill to see your change work in the real image. Tests prove the parts; the skill shows what a member would see.

Write the PR body from `.github/pull_request_template.md`. `gh pr create --body` does not load the template, so copy its sections yourself.

## Rules a tool enforces

Do not restate these rules in prose. Read the failure message and fix what it names.

- Import boundaries, forbidden calls, switches and maps that must name every service, and structs that must set every field: `.golangci.yml`. Each message says what to do instead.
- Unreachable functions: `make deadcode`.
- An account with a name and a service that exists: `listens.NewAccount` checks both, and no other package can fill in an `Account`.
- What members see: golden files in `internal/digest/testdata` and `internal/bot/testdata`. If you change it on purpose, run `make golden` and review the JSON diff.
- Decoders, paging, escaping and message splitting: fuzz targets named `Fuzz*`. Their seeds run in `make check`. Run `make fuzz` after you change one of these.
- Recovery from outages: `TestSimulation*` in `internal/bot` runs the watchdog and the weekly digest through random outages on a fake clock. A failure prints the seed and the command that replays it.
- Tests that would not notice a bug: `make mutate` plants small bugs and fails when too few are caught. `make mutate-diff` does it for your changed lines only. Read each `LIVED` line: add a test, or satisfy yourself that the change makes no difference.

## Before you add a rule here

Ask whether a tool can check the rule. A state that must not exist goes in a type with a constructor. A boundary goes in `depguard`. An output shape goes in a golden file. A property that holds for every input goes in a fuzz target. Behavior over time goes in a simulation. Write a rule in this file only when it needs judgment.

## Judgment calls

- A new listening service implements `listens.Source` in its own package under `internal/`. `main.go` adds the service to `listens.Sources`. The digest and the bot do not change.
- One user's failure must not stop the digest for the other users. Report the failure in that user's embed.
- Test through the package's exported API with a fake server or a fake `listens.Source`. Do not assert on private helpers.
- Test anything that waits inside `synctest.Test`, so it runs on a fake clock. Do not add a knob to production code to make a test faster.
- Give a new kind of outside call a span with `trace.Start`, and never put a URL or a token in its name or attributes. `internal/redact` already removes request URLs from every logged or traced error.
