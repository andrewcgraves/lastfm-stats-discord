# The digest

Once a week the bot posts what everyone listened to: a section for each member with top tracks and artists, and a chart of plays per day. `/manual-trigger` posts the same digest at once.

## Sub-features

- `digest-manual` answers `/manual-trigger` with the digest.
- `digest-scheduled` posts it on schedule, to the channel chosen with `/channels` ([channels.md](channels.md)).
- `digest-failed-member` shows a note for a member whose service fails, and everyone else as usual.
- `digest-quiet-member` says that the member listened to nothing.
- `digest-escaping` shows names such as `*NSYNC` as they are, without breaking the formatting.
- `digest-chart` attaches a chart with a line for each member.

## How to get to it (user POV)

- `/manual-trigger`
- Wait for the schedule. The default is Saturday at 12:30.

## Driving it with verify-lastfm-bot

Preconditions: link one account of each kind, or only the kind you need.

- `slash 1001 link-listenbrainz listenbrainz-username=busy_bea`
- `slash 1002 link-listenbrainz listenbrainz-username=failing_fay`
- `slash 1003 link-lastfm lastfm-username=BusyBob`
- `slash 1004 link-lastfm lastfm-username=QuietKim`

Then:

- **Manual.** `slash 1001 manual-trigger` prints a section for each of the four members. 1002 has "Couldn't load", 1004 has the note for a quiet week, and the artist is written `\*NSYNC`.
- **Scheduled.** `digest` prints one `post` with the same sections.
- **Chart.** Both commands save `plays.png` and print its path. Open it.
- **All of it.** The `manual-digest` and `scheduled-digest` journeys of `all`.

## Gotchas

- A failing account adds about 14 seconds, because the bot retries before it gives up.
- `digest` restarts the bot twice, once for a five-second schedule and once to put the default back.
- The two entry points send the digest in different ways. Proving one does not prove the other.
