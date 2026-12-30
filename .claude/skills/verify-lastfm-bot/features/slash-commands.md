# Slash commands

Members type `/` and find the bot's commands. `/ping` answers at once with the round trip time. The bot's status says that it is listening to music, and the last line of its About Me is the running version.

## Sub-features

- `commands-registered` offers `/ping`, `/manual-trigger`, `/channels` and a link command for each configured service.
- `ping` replies "Pong..." with the round trip time.
- `profile` shows the status and the version, and keeps the text the owner wrote in About Me.

## How to get to it (user POV)

- Type `/` in any channel of the server.
- Open the bot's profile.

## Driving it with verify-lastfm-bot

- **Ping.** `slash 1001 ping` prints `Pong... (round trip ...)`.
- **Registered.** `slash 1001 nope` fails and lists the commands the server has.
- **Profile.** `cleanup` writes `presence` and `about_me` to `.verify/local/world.json`.
- **All of it.** The `commands` journey of `all`.

## Gotchas

- `/link-lastfm` exists because this stack sets `LASTFM_API_KEY`. Without that setting the bot does not offer it.
