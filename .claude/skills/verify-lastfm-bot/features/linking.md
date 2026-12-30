# Linking an account

A member gives their ListenBrainz or Last.fm name. The bot checks that the account exists, stores it, and confirms with a link emoji. A member has one link, so linking again replaces it.

## Sub-features

- `link` stores the account under the service's own spelling.
- `link-unknown` says that it couldn't find the user, and stores nothing.
- `relink` replaces the earlier link, also across services.

## How to get to it (user POV)

- `/link-listenbrainz listenbrainz-username:<name>`
- `/link-lastfm lastfm-username:<name>`

## Driving it with verify-lastfm-bot

- **Link.** `slash 1001 link-listenbrainz listenbrainz-username=busy_bea` confirms the link. `links` has the row `1001,listenbrainz,busy_bea`.
- **Relink.** `slash 1001 link-lastfm lastfm-username=busybob` replaces it. `links` has `1001,lastfm,BusyBob`, in Last.fm's spelling.
- **Unknown.** `slash 1002 link-lastfm lastfm-username=nobody` says "couldn't find". `links` has no row for 1002.
- **All of it.** The `link` journey of `all`.

## Gotchas

- Prove both commands. They use different services and different code.
- ListenBrainz has no canonical spelling, so the bot stores that name as typed.
