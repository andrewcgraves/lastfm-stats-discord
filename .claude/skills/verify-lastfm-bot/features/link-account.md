# Link an account

A member links their Discord account to one ListenBrainz or Last.fm user. The bot checks the name with the service, stores the service's spelling, and replaces any earlier link.

## Sub-features

- `link-listenbrainz` links a ListenBrainz user.
- `link-lastfm` links a Last.fm user. The command exists only when `LASTFM_API_KEY` is set.
- `link-not-found` rejects a name the service does not know and stores nothing.
- `link-replace` replaces the member's earlier link, on either service.

## How to get to it (user POV)

- Type `/link-listenbrainz listenbrainz-username:<name>` in Discord.
- Type `/link-lastfm lastfm-username:<name>` in Discord.

## Driving it with verify.sh

Preconditions:

- `verify.sh launch` succeeded.
- A person is available to type commands in the test server.

- **Link.** **Person** types `/link-listenbrainz listenbrainz-username:<real user>`. Discord shows `(@member) :link: (<name>)`. Run `verify.sh logs`. The log has `linked account` with `service=listenbrainz`. Run `verify.sh links`. The table has the member's `discordID` with `listenBrainzName`.
- **Not found.** **Person** types `/link-listenbrainz listenbrainz-username:no-such-user-zzz-verify`. Discord shows `I couldn't find a ListenBrainz user called`. Run `verify.sh links`. The table is unchanged.
- **Replace.** **Person** links a second real name. Run `verify.sh links`. The table has one item for that `discordID`, with the new name.
- **Proof.** Keep `.verify/<run>/bot.log` and `.verify/<run>/links.json`. Ask the person for a screenshot of the reply.

## Gotchas

- A bot cannot invoke a slash command, so no step here runs without a person. With no person, report every sub-feature as not driven.
- `verify.sh seed` writes the table directly. It does not exercise the name check or the reply.
- Slash commands can take up to a minute to appear after the first `launch` in a server.
- `/link-lastfm` is not registered without `LASTFM_API_KEY`. Its absence from the command list is the expected result in that case.
