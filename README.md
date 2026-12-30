# lastfm-stats-discord

A Discord bot that posts a weekly digest of each member's listening (top
tracks, top artists and play count), with a chart of everyone's plays per day.
Each member links one account, on either [Last.fm](https://www.last.fm) or
[ListenBrainz](https://listenbrainz.org), and the digest reads them from the
service they linked.

ListenBrainz is free and needs no API key. A ListenBrainz user can connect
Spotify on the
[music services settings page](https://listenbrainz.org/settings/music-services/details/)
so their plays are recorded automatically. Last.fm now requires a paid Pro subscription for API
keys, so Last.fm support is only enabled when `LASTFM_API_KEY` is set.

The Docker image is published to Docker Hub as
[`andrewcgraves/lastfm-bot`](https://hub.docker.com/repository/docker/andrewcgraves/lastfm-bot).

## Slash commands

| Command | What it does |
| --- | --- |
| `/link-listenbrainz listenbrainz-username:<name>` | Links your Discord account to a ListenBrainz user (the name is checked against ListenBrainz first). |
| `/link-lastfm lastfm-username:<name>` | Links your Discord account to a Last.fm user (the name is checked against Last.fm first). Only registered when `LASTFM_API_KEY` is set. |
| `/manual-trigger` | Posts this week's digest right now. |
| `/channels show` | Shows which channel each kind of message is posted to. |
| `/channels set messages:<kind> channel:<channel>` | Changes that channel, after checking that the bot can post there. |
| `/ping` | Health check; replies with the round-trip time to Discord. |

Each Discord account has one link. Linking again, on either service, replaces
the previous link.

`/channels` needs the Manage Server permission, which you can change under
Server Settings → Integrations. It only works in the server `CHANNEL_ID`
belongs to. If a chosen channel is later deleted or closed to the bot, the
digest goes to `CHANNEL_ID` with a note saying so.

## Running

```sh
docker run -d --name lastfm-bot --restart unless-stopped \
  --env-file ./bot.env \
  -p 8080:8080 \
  andrewcgraves/lastfm-bot:latest
```

**Always run it with a restart policy** (`--restart unless-stopped`, or your
platform's equivalent). If the bot cannot recover its Discord connection on
its own, it exits on purpose so that the restart gives it a clean slate.

Variables can also come from a `.env` file: the bot reads `.env` in its
working directory, plus the file named by `ENV_FILE` if set. Variables already
set in the environment win over the file.

### Configuration

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `DISCORD_TOKEN` | yes | | Bot token. |
| `CHANNEL_ID` | yes | | Default channel for everything the bot posts, until `/channels set` picks another. The server it belongs to is the only one that can use `/channels`. |
| `DATABASE_URL` | yes | | Postgres connection string for the account links and channel choices. On Railway, set it to `${{Postgres.DATABASE_URL}}`. The bot creates its tables itself. |
| `LASTFM_API_KEY` | | | Last.fm API key. Needs a Last.fm Pro subscription. Without it, Last.fm is disabled and `/link-lastfm` is not offered. |
| `LISTENBRAINZ_TOKEN` | | | ListenBrainz user token (from your ListenBrainz settings). Optional: it raises the API rate limits. |
| `SPOTIFY_ID` / `SPOTIFY_SECRET` | | | Spotify app credentials, used for artist thumbnails. Without them, embeds have no thumbnail. |
| `DIGEST_SCHEDULE` | | `30 12 * * 6` | Cron expression for the weekly post (default: Saturdays 12:30). |
| `DIGEST_TIMEZONE` | | `UTC` | IANA time zone for the schedule and the graph's days, e.g. `America/Los_Angeles`. |
| `DIGEST_ACTIVITY_GRAPH` | | `true` | End the digest with a chart of plays per day, over the seven full days before it is posted. `false` turns it off. |
| `HEALTH_PORT` | | `8080` (or `PORT`) | Port for `GET /healthz`. `off` disables it. |
| `WATCHDOG_RECONNECT_AFTER` | | `5m` | Force a fresh gateway connection after the connection has been unhealthy this long. |
| `WATCHDOG_EXIT_AFTER` | | `30m` | Exit (for a supervisor restart) after the connection has been unhealthy this long. `0` disables. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | | | Send traces to this OpenTelemetry collector over HTTP, e.g. `http://collector:4318`. Without it, tracing is off. See [Tracing](#tracing). |
| `LOG_LEVEL` | | `info` | `debug`, `info`, `warn` or `error`. |

`TABLE_NAME`, `AWS_REGION`, `LASTFM_API_SECRET` and `BACKBLAZE_*` are no
longer used. The graph is now
attached to the Discord message directly, so Backblaze isn't needed.

## How it stays up

- **Gateway:** discordgo reconnects on its own. A watchdog also checks the
  connection every 30s (connected, with heartbeat ACKs arriving). If the
  connection stays unhealthy it forces a new one. If even that fails for
  `WATCHDOG_EXIT_AFTER`, the process exits so it can be restarted.
- **Startup:** startup does not crash-loop during a Discord outage. The
  connection is retried with backoff, and only an invalid token makes the
  bot give up. If Postgres is down, the bot starts anyway and creates its
  tables once Postgres is back.
- **No crashes from bad data:** every command, scheduled job and per-user
  digest section is isolated with panic recovery. One user's Last.fm or
  ListenBrainz error shows up as a note in their own embed and doesn't block
  everyone else's digest.
- **Timeouts and retries everywhere:** Last.fm, ListenBrainz, Spotify
  and Discord calls all have timeouts and retry transient failures.
  Last.fm and ListenBrainz calls are rate limited, and ListenBrainz's
  `X-RateLimit-Reset-In` is honoured.
- **Discord limits:** digests are split into messages of at most 10
  embeds / 6000 characters. Slash commands acknowledge within Discord's
  3-second window and send their result afterwards.

## Tracing

A trace shows what one digest or command did: each member, each Last.fm or
ListenBrainz request and its retries, each database call and each Discord
message, with timings and errors. The other standard `OTEL_EXPORTER_OTLP_*`
variables (such as `OTEL_EXPORTER_OTLP_HEADERS` for a hosted service's API key)
and `OTEL_SERVICE_NAME` work too. Only the HTTP protocol is supported, not gRPC.

Spans never hold request URLs, because those contain the Last.fm API key and
Discord's interaction tokens. Error text can contain a member's username.

## Development

```sh
make check          # everything that must pass before a push. CI runs the same target
make golden         # rewrite the golden files after an intended output change
make fuzz           # run every fuzz target for 10s each (FUZZTIME=1m for longer)
make mutate         # plant small bugs and list the ones no test catches
make mutate-diff    # the same, for the lines that differ from origin/main
make verify         # run the real image through every journey against fake services
go run .            # reads .env in the working directory too
```

You need Go and Docker. Tool versions are pinned in the `Makefile`.
`.golangci.yml` holds the lint rules, including which package may import which.
`AGENTS.md` lists what each check enforces.

The store tests get a throwaway Postgres from `scripts/with-postgres.sh`. Set
`TEST_DATABASE_URL` to use your own instead.

### Testing in your own server with Docker

`compose.local.yaml` runs the bot built from your checkout against its own
Postgres, so it never touches the real database.

1. Create a separate test bot in the
   [Discord developer portal](https://discord.com/developers/applications) and
   invite it to your server with the `bot` and `applications.commands` scopes.
   Don't reuse the production token: both bots would answer every command.
2. `cp .env.example .env` and fill in `DISCORD_TOKEN` and `CHANNEL_ID`.
3. `docker compose -f compose.local.yaml up --build`

Account links persist between runs. `docker compose -f compose.local.yaml down -v`
wipes them.

Code layout:

- `main.go`: wiring, scheduler, graceful shutdown
- `internal/bot`: Discord session, slash commands, watchdog, health endpoint
- `internal/digest`: builds the digest embeds and the activity graph
- `internal/listens`: the shared domain (services, listens, the `Source` interface)
- `internal/lastfm`: Last.fm API client
- `internal/listenbrainz`: ListenBrainz API client
- `internal/artwork`: Spotify artist-image lookup
- `internal/store`: Postgres account links and channel choices, and the reader for the old DynamoDB export
- `internal/config`: environment configuration
- `internal/redact`: keeps the secrets in request URLs out of logs and traces
- `internal/trace`: OpenTelemetry spans
- `cmd/verify`, `internal/fakeworld`: run the real image against a fake Discord and fake listening services
- `internal/golden`, `internal/listenstest`, `internal/pgtest`, `internal/tracetest`: test support

## Moving from DynamoDB

Earlier versions kept the links in DynamoDB. To copy them into Postgres once:

1. In AWS CloudShell, run
   `aws dynamodb scan --table-name discord-lastfm-map --output json > links.json`
   and download `links.json`.
2. In Railway, open the Postgres service and enable a TCP proxy
   (Settings → Networking → TCP Proxy). This gives it a `DATABASE_PUBLIC_URL`.
3. From your checkout, run
   `DATABASE_URL='<DATABASE_PUBLIC_URL>' go run . import-dynamo links.json`.
   Pass `-` instead of a file name to read the scan from stdin.
4. Remove the TCP proxy.

The import only adds accounts that have no link yet, so links made in Postgres
since the move are kept, and running it again is safe.
