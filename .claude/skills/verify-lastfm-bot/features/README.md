# Features

Each file is the recipe for one thing members or operators rely on. Commands are written without their prefix, `go run ./cmd/verify`.

- [slash-commands.md](slash-commands.md): the commands in the server, `/ping`, and the bot's profile
- [linking.md](linking.md): `/link-listenbrainz` and `/link-lastfm`
- [digest.md](digest.md): the digest, from `/manual-trigger` and on schedule
- [channels.md](channels.md): `/channels`, and what happens when the chosen channel is deleted
- [outages.md](outages.md): Discord, the database or a reply goes missing
- [operating.md](operating.md): settings, health check and shutdown

Preconditions for all of them: `launch` has finished. The database starts empty, so link accounts before you look at a digest.

If you cannot reach a feature, report which command you ran, what it printed, and the evidence file. Do not report the feature as verified from the log alone.
