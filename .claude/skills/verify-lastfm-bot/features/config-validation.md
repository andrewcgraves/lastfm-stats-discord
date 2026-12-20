# Config validation

An operator who starts the bot with missing or invalid settings gets every problem listed at once on stderr and exit code 2, before the bot contacts any service.

## Sub-features

- `config-required` reports each missing required variable.
- `config-invalid` reports every invalid value in one run.
- `healthcheck-down` exits 1 from `healthcheck` when no bot is listening.

## How to get to it (user POV)

- Run the binary, or the Docker image, without `DISCORD_TOKEN`, `CHANNEL_ID`, or `TABLE_NAME`.
- Run it with an invalid `DIGEST_SCHEDULE`, `DIGEST_TIMEZONE`, or `HEALTH_PORT`, or with only one of `SPOTIFY_ID` and `SPOTIFY_SECRET`.
- Run `discord-bot healthcheck`, as the Docker `HEALTHCHECK` does.

## Driving it with verify.sh

Preconditions:

- Go is installed. Docker and `.env` are not needed.

- **All cases.** Run `verify.sh config-check`. It prints three `ok` lines and exits 0.
- **Proof.** Read `.verify/<run>/config-check.txt`. Each case shows the command, the output, and `exit=2` for the two config cases or `exit=1` for `healthcheck`.

## Gotchas

- The binary also reads `.env` from its working directory. `config-check` runs it in an empty temporary directory with `ENV_FILE=/nonexistent` so a local `.env` cannot hide a missing variable.
- A new required variable or validation rule needs a new expected line in `cmd_config_check` in `verify.sh`.
