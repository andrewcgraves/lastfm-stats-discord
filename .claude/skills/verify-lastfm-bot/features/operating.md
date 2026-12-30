# Running the bot

An operator starts the image with environment variables. A wrong setting stops it with a list of every problem. Docker asks it for its health, and stops it with SIGTERM.

## Sub-features

- `config-errors` exits with status 2 and names every missing or invalid setting at once.
- `healthcheck` exits with 0 when the bot is connected and 1 when it is not.
- `shutdown` leaves Discord and exits with status 0.

## How to get to it (user POV)

- `docker run` with the settings from the README.
- `docker ps` shows the health.
- `docker stop`

## Driving it with verify-lastfm-bot

- **All of it.** `all` runs these as the `config`, `commands`, `gateway-outage` and `shutdown` journeys. Read `.verify/local/config.txt` for the exact output of each start, and `.verify/local-outages/shutdown.txt` for the time and exit status.
- **By hand.** `launch` prints the image's name on the `run image` line. `docker run --rm --network none <image>` lists the required settings and exits with status 2.

## Gotchas

- The `config` journey gives its containers no network at all, so it cannot tell whether a valid setup would connect. The other journeys do.
