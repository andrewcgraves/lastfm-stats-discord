---
name: verify-lastfm-bot
description: "Drive the lastfm-stats-discord bot built from this checkout and capture proof that it works: config validation, the health endpoint, the weekly digest posted to Discord, and the slash commands. Use after any change to main.go or internal/, or when asked to prove the bot works beyond `make check`."
---

# Verify lastfm-stats-discord

`make check` proves the code. This skill proves the running bot. Every step goes through `verify.sh` in this folder. Run it from anywhere inside the repo.

```sh
.claude/skills/verify-lastfm-bot/verify.sh <command>
```

Read `features/README.md` before you drive a feature. Each feature file is the recipe for one user-facing behavior.

## What needs Discord and what does not

- `config-check` needs only Go. Run it on every change.
- Every other command needs Docker and a `.env` at the repo root with `DISCORD_TOKEN` and `CHANNEL_ID` for a **test bot**. Follow "Testing in your own server with Docker" in `README.md` to create one. If `.env` is missing, `verify.sh` stops and says so. Ask the user for a test bot. Never use the production token: both bots would answer every command.
- A bot cannot invoke a slash command. The `/ping`, `/link-*`, and `/manual-trigger` journeys need a person to type the command in Discord. Ask the user to do that, then capture the result with `verify.sh logs`. Never report a slash command as verified from the scheduled digest alone.

## Launch

```sh
verify.sh launch
```

`launch` builds the image from the working tree, starts DynamoDB Local with an empty `links` table, starts the bot, and waits up to 120 seconds for the log line `connected to discord`. It then runs `doctor`. The stack is ready when `doctor` prints `ok   healthz`.

The bot serves `GET /healthz` on `127.0.0.1:18080`. Set `VERIFY_PORT` to change the port.

If the bot exits, `launch` prints its last 30 log lines. `discord rejected the bot token (401 Unauthorized)` means the token in `.env` is wrong.

## Doctor

```sh
verify.sh doctor
```

`doctor` changes nothing. It fails unless all of these hold:

- This run's bot container is running.
- Port `VERIFY_PORT` maps to that container.
- The bot logged `version=<short sha>` for the current `HEAD`, with `-dirty` when the tree has uncommitted changes. A mismatch means you edited code after `launch`. Run `launch` again.
- `GET /healthz` returns 200.

Run `doctor` first whenever a result looks wrong.

## Drive

| Command | What it does |
| --- | --- |
| `verify.sh config-check` | Builds the binary and runs it with missing and invalid settings. Expects exit 2 and one line per problem. Also expects `healthcheck` to exit 1 when no bot is running. |
| `verify.sh seed <discord-id> <lastfm\|listenbrainz> <name>` | Writes one account link to DynamoDB Local, then prints the table. Seed data only. It does not prove `/link-*`. |
| `verify.sh links` | Prints every account link in DynamoDB Local. |
| `verify.sh digest` | Restarts the bot with a schedule of every minute, waits up to 300 seconds for `weekly digest posted`, restores the default schedule, and saves the bot log and the channel's last 10 messages. |
| `verify.sh logs [lines]` | Prints and saves the bot's last log lines (default 100). |

ListenBrainz is the real public API and needs no key. Seed a real ListenBrainz user name. Last.fm is on only when `.env` has `LASTFM_API_KEY`.

## Evidence

Evidence goes in `.verify/<run>/` at the repo root. `<run>` is `local` unless you set `VERIFY_RUN`. The directory is git-ignored.

| File | Written by | Proves |
| --- | --- | --- |
| `config-check.txt` | `config-check` | Each command line, its output, and its exit code. |
| `healthz.txt` | `doctor` | The health response body and status code. |
| `links.json` | `seed`, `links` | The stored account links. |
| `digest.log` | `digest` | The bot's log from the digest run. |
| `channel-messages.json` | `digest` | The messages Discord holds for the channel, read back through the Discord API. |
| `bot.log` | `logs`, `cleanup` | The bot's log. |

Proof standards:

- Capture the action and the result. For the digest, that is `digest.log` and `channel-messages.json` together.
- Check the side effect, not only the log. `weekly digest posted` is the bot's claim. `channel-messages.json` is what Discord received.
- `channel-messages.json` needs the bot to have Read Message History in the channel. Without it the file is empty and `digest` prints a warning. Report that as unverified.
- `seed` writes straight to the table. Use it to set up a digest. It is not proof of a link command.

## Cleanup

```sh
verify.sh cleanup
```

`cleanup` saves the bot log, then removes this run's containers, network, and DynamoDB volume. It keeps `.verify/<run>/`. It touches only the Compose project `verify-lastfm-bot-<run>`. Run it after every attempt, including a failed one.

## Isolation

- Two runs on one machine need different `VERIFY_RUN` and `VERIFY_PORT` values.
- Two bots must never share one token. Discord drops the older gateway session and both answer commands. Before `launch`, check that no other stack uses the same `.env` (`docker compose -f compose.local.yaml ps`). If one does, stop and ask the user.
- `launch` registers the slash commands in every server the test bot is in.
- `digest` posts a real message to the channel in `.env`. Tell the user before the first run.
