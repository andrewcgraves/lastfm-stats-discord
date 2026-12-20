# Manual trigger and ping

A member can post this week's digest on demand with `/manual-trigger` and check that the bot is alive with `/ping`.

## Sub-features

- `ping` replies `Pong...` with the gateway latency.
- `manual-trigger` replies with the digest in the channel where the command was typed.
- `manual-trigger-busy` replies "A digest is already being generated" while another digest is running.

## How to get to it (user POV)

- Type `/ping` in Discord.
- Type `/manual-trigger` in Discord.

## Driving it with verify.sh

Preconditions:

- `verify.sh launch` succeeded.
- A person is available to type commands in the test server.

- **Ping.** **Person** types `/ping`. Discord shows `Pong... (gateway latency <n>ms)`. Run `verify.sh logs 20`. The log has `handled command` for `ping`.
- **Manual trigger.** **Person** types `/manual-trigger`. Discord shows the digest embeds as the reply. Run `verify.sh logs 20`. The log has `handled command` for `manual-trigger` and no `building digest` error.
- **Proof.** Keep `.verify/<run>/bot.log`. Ask the person for a screenshot of each reply.

## Gotchas

- A bot cannot invoke a slash command, so no step here runs without a person. With no person, report every sub-feature as not driven.
- The reply to `/manual-trigger` is an interaction response. If the person typed it in the channel in `.env`, a later `verify.sh digest` also captures it in `channel-messages.json`.
- `manual-trigger-busy` needs two people, or one person typing twice within the fetch time. Report it as not driven when the digest finishes too fast to overlap.
