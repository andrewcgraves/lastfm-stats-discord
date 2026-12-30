# Channels

A member with Manage Server chooses where the bot posts each kind of message. `/channels show` lists the choices, and `/channels set` changes one. Until then, everything goes to the default channel.

## Sub-features

- `channels-hidden` keeps the command away from members without Manage Server.
- `channels-set` moves the weekly digest, and the choice survives a restart.
- `channels-refused` changes nothing when the bot may not post in the channel, and names the missing permissions.
- `channels-deleted` posts the digest in the default channel, with a note, when the chosen channel is gone.

## How to get to it (user POV)

- Type `/channels` in the server the bot posts to. Only the member who typed it sees the reply.

## Driving it with verify-lastfm-bot

Preconditions: link one account, with `slash 1001 link-listenbrainz listenbrainz-username=busy_bea`.

- **Hidden.** `slash 1001 "channels show"` fails, because the app does not offer the command to that member.
- **Refused.** `slash 3001 "channels set" "messages=Weekly listening digest" channel=read-only` says that nothing was changed.
- **Set.** The same command with `channel=stats` confirms. Then `digest` prints a `post` in `#stats`.
- **Deleted.** `delete-channel stats`, then `digest` prints a note and the digest in `#music`.
- **All of it.** The `channels` journey of `all`.

## Gotchas

- `/manual-trigger` answers where it was typed, whatever `/channels` says.
- `delete-channel` cannot be undone. Run `launch` again to get the channel back.
