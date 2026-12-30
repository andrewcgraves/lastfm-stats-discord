# Outages

When Discord drops the bot, it comes back by itself. When the database is down, commands ask the member to try again, and work once it is back. Neither needs a restart.

## Sub-features

- `gateway-outage` turns the health endpoint to 503 while the bot is offline, then to 200 again.
- `database-outage` answers commands with an error instead of silence.
- `lost-reply` is a digest that Discord stored, while the bot never got the answer.

## How to get to it (user POV)

- Members see the bot go offline and return.
- A command answers "Please try again".

## Driving it with verify-lastfm-bot

- **Gateway.** `fault gateway on`, then `doctor` fails with health 503. `fault gateway off`, and within 30 seconds `doctor` passes again.
- **Database.** `fault database on`, then `slash 1001 manual-trigger` says "Please try again". `fault database off`, and the same command works.
- **Lost reply.** Link an account, then `fault lost-reply on` and `digest`. It prints every copy the channel received.
- **Same process.** The `gateway-outage` and `database-outage` journeys of `all` also check that the bot was not restarted.

## Gotchas

- A member cannot use commands while the gateway is down, so `slash` fails and says so.
- `lost-reply` hits one message and then turns itself off. `all` does not cover it.
- The longer the gateway outage, the longer the wait for the next attempt.
