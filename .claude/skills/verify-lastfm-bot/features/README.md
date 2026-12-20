# lastfm-stats-discord verification map

This directory is the maintained source for verifying the user-facing behavior of the bot. Read this index before you drive the bot, then use the matching feature file as the recipe.

## Baseline preconditions

- Run every command as `.claude/skills/verify-lastfm-bot/verify.sh <command>`, written below as `verify.sh <command>`.
- `config-validation` needs only Go.
- Every other feature needs Docker, a `.env` with a test bot's `DISCORD_TOKEN` and `CHANNEL_ID`, and a stack started by `verify.sh launch`.
- Run `verify.sh doctor` and require exit code 0 with no `FAIL` line before you drive a feature.
- Never drive a bot that this verification run did not start.

## Driving conventions

- Start each recipe from a fresh `verify.sh launch` unless its preconditions say otherwise.
- A step marked **Person** needs the user to act in Discord. Ask them, wait, then capture the result.
- Treat every command as literal.
- Run `verify.sh cleanup` when you finish. Cleanup keeps the evidence.

## Proof and skip reporting

- Evidence is in `.verify/<run>/`. Name the file for every claim.
- Capture the action and the resulting state, not only the final log line.
- Report a step you could not run with the command you tried and the precondition that was missing.
- Do not report a slash command as verified through the scheduled digest, or a link command through `verify.sh seed`.

## Feature entry contract

Each feature file starts with an H1 title and one paragraph that describes the user-visible behavior. It then uses four H2 sections in this order: `Sub-features`, `How to get to it (user POV)`, `Driving it with verify.sh`, and `Gotchas`.

## Features

- [Config validation](./config-validation.md) covers missing and invalid settings and the `healthcheck` subcommand with no bot running. Needs no Discord.
- [Health endpoint](./health.md) covers `GET /healthz` and the `healthcheck` subcommand against a running bot.
- [Weekly digest](./weekly-digest.md) covers the scheduled post to the channel.
- [Link an account](./link-account.md) covers `/link-listenbrainz` and `/link-lastfm`.
- [Manual trigger and ping](./manual-trigger-and-ping.md) covers `/manual-trigger` and `/ping`.
