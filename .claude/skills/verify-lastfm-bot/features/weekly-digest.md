# Weekly digest

On its schedule, the bot posts one embed per linked member to the configured channel, with that member's play count, top five tracks, and top five artists for the last seven days.

## Sub-features

- `digest-post` posts the digest to the channel on schedule.
- `digest-user-embed` shows play count, top tracks, and top artists for a member with listens.
- `digest-quiet-user` says a member with no listens listened to nothing this week.
- `digest-failed-user` shows a "Couldn't load" note for one member and still posts the others.
- `digest-empty` invites members to link when nobody has linked.
- `digest-graph` attaches a plays-per-day chart when `DIGEST_ACTIVITY_GRAPH=true`.

## How to get to it (user POV)

- Wait for the schedule in `DIGEST_SCHEDULE` (default Saturdays 12:30 in `DIGEST_TIMEZONE`).
- Type `/manual-trigger` in Discord. See [Manual trigger and ping](./manual-trigger-and-ping.md).

## Driving it with verify.sh

Preconditions:

- `verify.sh launch` succeeded.
- The user knows a message will appear in the test channel.

- **Empty.** With no links, run `verify.sh digest`. It prints `ok   ... weekly digest posted`. `channel-messages.json` has a newest message whose embed title is `Weekly digest`.
- **Seed a member.** Run `verify.sh seed <discord-id> listenbrainz <real ListenBrainz user>`. The table print shows the link.
- **Member embed.** Run `verify.sh digest`. The newest message in `channel-messages.json` has an embed titled `<user>'s plays: <n>` with a `listenbrainz.org/user/` URL.
- **Failed member.** Run `verify.sh seed <other-id> listenbrainz no-such-user-zzz-verify`, then `verify.sh digest`. One embed description starts with `Couldn't load`. The other member's embed is still present.
- **Proof.** Keep `.verify/<run>/digest.log` and `.verify/<run>/channel-messages.json`.

## Gotchas

- `digest` waits for the next minute boundary, then for the fetches. Allow up to 300 seconds.
- `channel-messages.json` is empty when the bot lacks Read Message History. The log line alone is the bot's claim, not proof.
- Play counts come from the live ListenBrainz API and change between runs. Assert the shape, not the number. `internal/digest/testdata` pins exact output.
- `digest-quiet-user` needs a real account with no listens in the last seven days. If you have none, report it as not driven.
- `digest-graph` needs `DIGEST_ACTIVITY_GRAPH=true` in `.env` and at least one member with listens. The message then lists a `.png` in `attachments`.
- Last.fm members show the "Couldn't load" note unless `.env` has `LASTFM_API_KEY`.
