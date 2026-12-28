// Package digest builds the weekly listening digest that the bot posts.
package digest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/artwork"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/trace"
	"github.com/bwmarrin/discordgo"
)

const (
	topN           = 5
	perUserTimeout = 90 * time.Second
	window         = 7 * 24 * time.Hour
	brandColor     = 0xD51007 // Last.fm red, for embeds that belong to no one service
	errorColor     = 0x808080
)

//exhaustive:enforce
var serviceColor = map[listens.Service]int{
	listens.LastFM:       0xD51007,
	listens.ListenBrainz: 0xEB743B,
}

// Users lists the linked accounts.
type Users interface {
	Users(ctx context.Context) ([]store.User, error)
}

// Builder assembles digests. All fields except Graph and Location are required.
type Builder struct {
	Sources listens.Sources
	Artwork artwork.Finder
	Users   Users
	Log     *slog.Logger

	// Graph adds a chart of daily plays per user.
	Graph bool
	// Location decides where day boundaries fall in the graph. Defaults to UTC.
	Location *time.Location

	now func() time.Time
}

// File is an attachment. Its bytes are kept so a send can be retried.
type File struct {
	Name        string
	ContentType string
	Data        []byte
}

// Digest is a ready-to-send weekly digest.
type Digest struct {
	Embeds []*discordgo.MessageEmbed
	Files  []File
}

// userListens is a user whose listens were fetched.
type userListens struct {
	user    store.User
	listens []listens.Listen
}

// Build creates the digest for every linked user. A failure for one user is
// reported inside that user's embed rather than aborting the whole digest; an
// error is returned only when nothing useful can be produced.
func (b *Builder) Build(ctx context.Context) (_ *Digest, err error) {
	ctx, end := trace.Start(ctx, "digest build")
	defer func() { end(err) }()

	users, err := b.Users.Users(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing linked users: %w", err)
	}
	sort.SliceStable(users, func(i, j int) bool {
		return strings.ToLower(users[i].Name()) < strings.ToLower(users[j].Name())
	})

	now := time.Now()
	if b.now != nil {
		now = b.now()
	}

	d := &Digest{}
	if len(users) == 0 {
		d.Embeds = append(d.Embeds, &discordgo.MessageEmbed{
			Title:       "Weekly digest",
			Description: b.emptyText(),
			Color:       brandColor,
		})
		return d, nil
	}

	weekStart := now.Add(-window)
	fetchFrom := weekStart
	if b.Graph {
		// The graph's first full day starts before the 7×24h week does.
		if start := graphStart(now, b.location()); start.Before(fetchFrom) {
			fetchFrom = start
		}
	}

	var fetched []userListens
	var failed []string
	for _, u := range users {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		embed, ls, ok := b.userSection(ctx, u, fetchFrom, weekStart, now)
		d.Embeds = append(d.Embeds, embed)
		if ok {
			fetched = append(fetched, userListens{u, ls})
		} else {
			failed = append(failed, u.Name())
		}
	}

	if b.Graph {
		if embed, f, err := b.activityGraph(fetched, failed, now); err != nil {
			b.Log.Warn("skipping activity graph", "err", err)
		} else if embed != nil {
			d.Files = append(d.Files, *f)
			d.Embeds = append(d.Embeds, embed)
		}
	}
	return d, nil
}

// emptyText invites members to link through each configured service.
func (b *Builder) emptyText() string {
	var cmds []string
	for _, s := range slices.Sorted(maps.Keys(b.Sources)) {
		cmds = append(cmds, fmt.Sprintf("`/link-%s`", s))
	}
	return fmt.Sprintf("Nobody has linked an account yet. Use %s to join in.", strings.Join(cmds, " or "))
}

// userSection fetches u's listens in [from, to] and renders their embed from
// the ones since weekStart. ok reports whether the listens were fetched; on
// failure the embed says so.
func (b *Builder) userSection(ctx context.Context, u store.User, from, weekStart, to time.Time) (embed *discordgo.MessageEmbed, ls []listens.Listen, ok bool) {
	log := b.Log.With("service", u.Service(), "user", u.Name(), "discord_id", u.DiscordID)
	ctx, end := trace.Start(ctx, "digest user", slog.String("service", string(u.Service())))
	var err error
	defer func() { end(err, slog.Int("listens", len(ls))) }()
	ctx, cancel := context.WithTimeout(ctx, perUserTimeout)
	defer cancel()

	defer func() {
		if r := recover(); r != nil {
			log.Error("panic while building user digest", "panic", r, "stack", string(debug.Stack()))
			embed, ls, ok = errorEmbed(u), nil, false
			err = fmt.Errorf("panic: %v", r)
		}
	}()

	src, configured := b.Sources[u.Service()]
	if !configured {
		err = errors.New("user is linked to a service that is not configured")
		log.Warn(err.Error())
		return errorEmbed(u), nil, false
	}
	ls, err = src.Listens(ctx, u.Name(), from, to)
	if err != nil {
		log.Error("fetching listens", "err", err)
		return errorEmbed(u), nil, false
	}
	week := slices.DeleteFunc(slices.Clone(ls), func(l listens.Listen) bool { return l.At.Before(weekStart) })
	return b.userEmbed(ctx, log, u, week), ls, true
}

func (b *Builder) userEmbed(ctx context.Context, log *slog.Logger, u store.User, ls []listens.Listen) *discordgo.MessageEmbed {
	embed := &discordgo.MessageEmbed{
		Title: truncate(fmt.Sprintf("%s's plays: %d", u.Name(), len(ls)), 256),
		URL:   u.ProfileURL(),
		Color: serviceColor[u.Service()],
	}
	if len(ls) == 0 {
		embed.Description = fmt.Sprintf("**<@%d> listened to nothing this week...**", u.DiscordID)
		return embed
	}

	tracks := top(ls, topN, func(l listens.Listen) entry { return entry{Track: l.Track, Artist: l.Artist} })
	artists := top(ls, topN, func(l listens.Listen) entry { return entry{Artist: l.Artist} })

	var sb strings.Builder
	fmt.Fprintf(&sb, "**<@%d>'s top listens.**", u.DiscordID)
	for i, t := range tracks {
		fmt.Fprintf(&sb, "\n%d. %s by *%s* (%d)", i+1, Escape(t.Track), Escape(t.Artist), t.Plays)
	}
	sb.WriteString("\n\n**Top Artists.**")
	for i, a := range artists {
		fmt.Fprintf(&sb, "\n%d. %s (%d)", i+1, Escape(a.Artist), a.Plays)
	}
	embed.Description = truncate(sb.String(), 4096)

	topArtist := artists[0].Artist
	if img, err := b.Artwork.ArtistImage(ctx, topArtist); err != nil {
		log.Warn("looking up artist image", "artist", topArtist, "err", err)
	} else if img != "" {
		embed.Thumbnail = &discordgo.MessageEmbedThumbnail{URL: img}
	}
	return embed
}

// entry is what top counts: a track (Track and Artist) or an artist (Artist only).
type entry struct {
	Track, Artist string
}

type tally struct {
	entry
	Plays int
	last  time.Time
}

// top counts ls by key and returns the n most played entries: most plays
// first, then the most recently played, then by name.
func top(ls []listens.Listen, n int, key func(listens.Listen) entry) []tally {
	byEntry := map[entry]*tally{}
	for _, l := range ls {
		k := key(l)
		t, ok := byEntry[k]
		if !ok {
			t = &tally{entry: k}
			byEntry[k] = t
		}
		t.Plays++
		if l.At.After(t.last) {
			t.last = l.At
		}
	}
	out := make([]tally, 0, len(byEntry))
	for _, t := range byEntry {
		out = append(out, *t)
	}
	slices.SortFunc(out, func(a, b tally) int {
		return cmp.Or(
			cmp.Compare(b.Plays, a.Plays),
			b.last.Compare(a.last),
			cmp.Compare(a.Track, b.Track),
			cmp.Compare(a.Artist, b.Artist),
		)
	})
	return out[:min(n, len(out))]
}

func errorEmbed(u store.User) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Title:       truncate(u.Name(), 256),
		URL:         u.ProfileURL(),
		Description: fmt.Sprintf("Couldn't load <@%d>'s stats from %s this time. :warning:", u.DiscordID, u.Service().Label()),
		Color:       errorColor,
	}
}

var markdownEscaper = strings.NewReplacer(
	`\`, `\\`, `*`, `\*`, `_`, `\_`, "`", "\\`", `~`, `\~`, `|`, `\|`, `>`, `\>`, `#`, `\#`, `[`, `\[`, `]`, `\]`,
)

// Escape neutralises Discord markdown in user-controlled text such as track
// names, so a title like "*NSYNC" doesn't break the formatting.
func Escape(s string) string { return markdownEscaper.Replace(s) }

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}
