# Health endpoint

An operator, or the Docker `HEALTHCHECK`, can ask the running bot whether its Discord gateway connection is healthy.

## Sub-features

- `healthz-ok` returns 200 with a JSON status while the gateway is connected.
- `healthcheck-ok` exits 0 from `discord-bot healthcheck` inside the container.
- `healthz-down` returns 503 while the gateway is disconnected.

## How to get to it (user POV)

- `GET /healthz` on the health port.
- `discord-bot healthcheck` in the container.
- The container's health status in `docker ps`.

## Driving it with verify.sh

Preconditions:

- `verify.sh launch` succeeded.

- **Endpoint.** Run `verify.sh doctor`. The line `ok   healthz {...}` shows the JSON body. `.verify/<run>/healthz.txt` ends with `200`.
- **Subcommand.** Run `docker compose -p verify-lastfm-bot-${VERIFY_RUN:-local} exec bot /discord-bot healthcheck; echo "exit=$?"`. It prints `exit=0`.
- **Container status.** Run `docker ps --filter name=verify-lastfm-bot --format '{{.Names}} {{.Status}}'`. The bot shows `(healthy)` after the 2 minute start period.

## Gotchas

- `healthz-down` has no recipe. The harness cannot cut the gateway connection without stopping the container. The watchdog tests in `internal/bot` cover it. Report it as not driven.
- With a wrong token the bot exits before the endpoint starts, so `doctor` fails on the container check, not on `healthz`.
