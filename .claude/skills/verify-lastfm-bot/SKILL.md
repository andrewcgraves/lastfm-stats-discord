---
name: verify-lastfm-bot
description: "Run the lastfm-stats-discord bot's real Docker image against a fake Discord, and prove what server members see: slash commands, account links, the weekly digest and its chart, and recovery from outages. Use after a change to main.go, internal/ or the Dockerfile, or when asked to verify, run, drive or try the bot. Needs Docker, but no bot token and no internet. Not for unit tests or lint; that is `make check`."
---

# Verify lastfm-stats-discord

The production image runs unmodified. Only the network around it is fake: a proxy plays Discord, ListenBrainz and Last.fm, and refuses what the real services refuse. Run every command from the repo root.

## Prove everything

```sh
go run ./cmd/verify all
```

This launches four stacks, runs every journey, prints one `ok` or `FAIL` line each with its evidence file, and always cleans up. It takes about 40 seconds with a warm build cache. Exit status 0 means that everything passed. If a run you launched by hand is still up, remove it with `cleanup` first. Add `-image <ref>` to test an image that is already in Docker instead of building one.

Run it after every change to the bot. To look at one behavior yourself, or to try something no journey covers, use the steps below.

## Launch

```sh
go run ./cmd/verify launch
```

Builds the image from the working tree and starts it with an empty database. It returns when the gateway is connected and the slash commands are registered, then runs `doctor`. Run it again after you edit code. `launch` and `all` empty the evidence folder first, so copy `.verify/<run>` before you run either if you still need it.

## Doctor

```sh
go run ./cmd/verify doctor
```

Changes nothing. It fails unless the run came from this checkout, runs the code you have now, is healthy, has sent nothing Discord would refuse, and has no way to the internet. Run it first when a result looks wrong.

## Drive

| Command after `go run ./cmd/verify` | What it does |
| --- | --- |
| `slash 1001 ping` | Uses a slash command as the member with that Discord ID, and prints what they see. Any number works as an ID. Options look like `lastfm-username=BusyBob`. |
| `slash 3001 "channels show"` | Uses a subcommand. Member 3001 is the only one with Manage Server. |
| `digest` | Makes the scheduled digest fire once and prints what was posted, and in which channel. |
| `links` | Prints the account links in Postgres. |
| `messages` | Prints everything the bot said in the server. |
| `delete-channel stats` | Deletes a channel for good. |
| `fault gateway on` | Breaks something until you turn it `off`. The faults are `gateway`, `database` and `lost-reply`. |
| `logs` | Prints the bot's log, including from before a restart. |

The accounts that exist on ListenBrainz and Last.fm are the `Listeners` table in `internal/fakeworld/listening.go`: a busy, a quiet and a failing one on each. Any other name is unknown.

The channels are `#music` (the default one), `#stats`, and `#read-only`, where the bot may not post.

Read `features/README.md` before you drive a feature.

## Evidence

Everything goes to `.verify/<run>/`, which git ignores. Each command prints the path of its transcript. Quote the transcript in your report.

- `attachments/` has the files the bot posted. Open the chart and look at it.
- `world.json` has every request, and every violation. `messages.json` has everything the bot said. `all` and `cleanup` write both.
- `logs/` has one log per container.
- `all` spreads over four runs: `<run>`, `<run>-schedule`, `<run>-outages` and `<run>-channels`.

## Cleanup

```sh
go run ./cmd/verify cleanup
```

Removes the containers, network, volume and images of this run, and nothing else. The evidence stays. Run it after every launch, also after a failed one.

## Isolation

Every command takes `-run <name>` (default `local`). Runs with different names, and runs from different checkouts, work at the same time. Ports are picked by Docker.

## When something fails

- A `FAIL` line says what was expected, what was seen, and where the evidence is. If the bot is wrong, fix the bot. If you meant to change what members see, update the expected text in `cmd/verify/journeys.go` and run `all` again. Never remove a check just to pass.
- `not part of the world` or `not a route this world knows` means the bot now calls something new. If that is intended, teach it to `internal/fakeworld` with the limits from the service's documentation.
- For a new user-facing behavior, add a journey to `cmd/verify/journeys.go` and a feature file here.

## What this does not prove

The fake Discord enforces documented limits and answers. It does not show how Discord renders a message, and it does not know undocumented behavior or rate limits. It knows only the permissions to view, post, embed and attach in a channel, and Manage Server. The listening services return fixed data in the documented shape. Say so when a change depends on any of these.
