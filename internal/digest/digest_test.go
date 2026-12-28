package digest

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/listenstest"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/tracetest"
)

type fakeSource struct {
	mu      sync.Mutex
	listens map[string][]listens.Listen
	errs    map[string]error
	panics  map[string]bool
	calls   []string
	from    time.Time // start of the last window requested
}

func (f *fakeSource) Lookup(_ context.Context, name string) (string, error) { return name, nil }

func (f *fakeSource) Listens(_ context.Context, name string, from, to time.Time) ([]listens.Listen, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !to.Equal(fixedNow) || to.Sub(from) < 7*24*time.Hour || to.Sub(from) >= 8*24*time.Hour {
		panic("listens window should be the week ending now, plus at most the rest of its first day")
	}
	f.calls = append(f.calls, name)
	f.from = from
	if f.panics[name] {
		panic("boom")
	}
	return f.listens[name], f.errs[name]
}

type fakeUsers struct {
	users []store.User
	err   error
}

func (f fakeUsers) Users(context.Context) ([]store.User, error) { return f.users, f.err }

type fakeArt struct {
	images map[string]string
	err    error
}

func (f fakeArt) ArtistImage(_ context.Context, a string) (string, error) { return f.images[a], f.err }

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

var fixedNow = time.Date(2026, 9, 19, 12, 30, 0, 0, time.UTC) // a Saturday

func newBuilder(sources listens.Sources, users []store.User) *Builder {
	return &Builder{
		Sources: sources,
		Artwork: fakeArt{images: map[string]string{"Artist A": "https://img/a.jpg"}},
		Users:   fakeUsers{users: users},
		Log:     quietLog(),
		now:     func() time.Time { return fixedNow },
	}
}

func lastfmOnly(src *fakeSource) listens.Sources { return listens.Sources{listens.LastFM: src} }

func lfmUser(id int64, name string) store.User {
	return store.User{DiscordID: id, Account: listenstest.Account(listens.LastFM, name)}
}

func lbUser(id int64, name string) store.User {
	return store.User{DiscordID: id, Account: listenstest.Account(listens.ListenBrainz, name)}
}

// plays returns n listens of track by artist, the latest hoursAgo before fixedNow.
func plays(n int, track, artist string, hoursAgo int) []listens.Listen {
	var out []listens.Listen
	for i := range n {
		out = append(out, listens.Listen{At: fixedNow.Add(-time.Duration(hoursAgo+i) * time.Hour), Track: track, Artist: artist})
	}
	return out
}

func concat(parts ...[]listens.Listen) []listens.Listen {
	var out []listens.Listen
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func TestBuildUserEmbed(t *testing.T) {
	src := &fakeSource{listens: map[string][]listens.Listen{"alice": concat(
		plays(2, "*Two*", "Artist B", 1),
		plays(3, "Song_One", "Artist A", 5),
		plays(1, "Other", "Artist A", 50),
	)}}
	d, err := newBuilder(lastfmOnly(src), []store.User{lfmUser(111, "alice")}).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Embeds) != 1 {
		t.Fatalf("got %d embeds", len(d.Embeds))
	}
	e := d.Embeds[0]
	if e.Title != "alice's plays: 6" {
		t.Errorf("title = %q (should count every listen)", e.Title)
	}
	if e.URL != "https://www.last.fm/user/alice" || e.Color != 0xD51007 {
		t.Errorf("url = %q, color = %#x", e.URL, e.Color)
	}
	want := "**<@111>'s top listens.**" +
		"\n1. Song\\_One by *Artist A* (3)" +
		"\n2. \\*Two\\* by *Artist B* (2)" +
		"\n3. Other by *Artist A* (1)" +
		"\n\n**Top Artists.**" +
		"\n1. Artist A (4)" +
		"\n2. Artist B (2)"
	if e.Description != want {
		t.Errorf("description =\n%s\nwant\n%s", e.Description, want)
	}
	if e.Thumbnail == nil || e.Thumbnail.URL != "https://img/a.jpg" {
		t.Errorf("thumbnail should be the top artist's image, got %+v", e.Thumbnail)
	}
}

func TestListenBrainzUserEmbed(t *testing.T) {
	src := &fakeSource{listens: map[string][]listens.Listen{"Carol": plays(1, "S", "Artist A", 1)}}
	sources := listens.Sources{listens.ListenBrainz: src}
	d, err := newBuilder(sources, []store.User{lbUser(3, "Carol")}).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	e := d.Embeds[0]
	if e.URL != "https://listenbrainz.org/user/Carol/" || e.Color != 0xEB743B {
		t.Errorf("url = %q, color = %#x", e.URL, e.Color)
	}
	if !strings.Contains(e.Description, "1. S by *Artist A* (1)") {
		t.Errorf("description = %q", e.Description)
	}
}

func TestTopListsAreCappedAndTieBroken(t *testing.T) {
	src := &fakeSource{listens: map[string][]listens.Listen{"u": concat(
		plays(2, "Old", "X", 40),   // 2 plays, last 40h ago
		plays(2, "Fresh", "X", 1),  // 2 plays, last 1h ago: beats Old
		plays(1, "Beta", "Y", 10),  // 1 play each, same time: by name
		plays(1, "Alpha", "Z", 10), //
		plays(1, "Same", "Y", 20),  // same title, different artists:
		plays(1, "Same", "Z", 30),  // two tracks, the sixth is dropped
	)}}
	d, err := newBuilder(lastfmOnly(src), []store.User{lfmUser(1, "u")}).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := "**<@1>'s top listens.**" +
		"\n1. Fresh by *X* (2)" +
		"\n2. Old by *X* (2)" +
		"\n3. Alpha by *Z* (1)" +
		"\n4. Beta by *Y* (1)" +
		"\n5. Same by *Y* (1)" +
		"\n\n**Top Artists.**" +
		"\n1. X (4)" +
		"\n2. Y (2)" +
		"\n3. Z (2)"
	if got := d.Embeds[0].Description; got != want {
		t.Errorf("description =\n%s\nwant\n%s", got, want)
	}
}

func TestNoListensThisWeek(t *testing.T) {
	d, err := newBuilder(lastfmOnly(&fakeSource{}), []store.User{lfmUser(222, "bob")}).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	e := d.Embeds[0]
	if e.Title != "bob's plays: 0" || !strings.Contains(e.Description, "<@222> listened to nothing this week") {
		t.Errorf("embed = %q / %q", e.Title, e.Description)
	}
	if e.Thumbnail != nil {
		t.Errorf("no thumbnail expected, got %+v", e.Thumbnail)
	}
}

// One user's failure (or a panic, or an unconfigured service) must not break
// the digest for others.
func TestFailuresAreIsolatedPerUser(t *testing.T) {
	spans := tracetest.Record(t)
	lfm := &fakeSource{
		listens: map[string][]listens.Listen{"good": plays(1, "S", "Artist A", 1)},
		errs:    map[string]error{"broken": errors.New("last.fm down")},
		panics:  map[string]bool{"panicky": true},
	}
	users := []store.User{lfmUser(1, "broken"), lfmUser(2, "good"), lfmUser(3, "panicky"), lbUser(4, "nowhere")}
	d, err := newBuilder(lastfmOnly(lfm), users).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Embeds) != 4 {
		t.Fatalf("got %d embeds, want 4", len(d.Embeds))
	}
	byTitle := map[string]string{}
	for _, e := range d.Embeds {
		byTitle[e.Title] = e.Description
	}
	checks := map[string]string{
		"broken":          "Couldn't load <@1>'s stats from Last.fm this time.",
		"good's plays: 1": "<@2>'s top listens",
		"panicky":         "Couldn't load <@3>'s stats from Last.fm this time.",
		"nowhere":         "Couldn't load <@4>'s stats from ListenBrainz this time.",
	}
	for title, want := range checks {
		if !strings.Contains(byTitle[title], want) {
			t.Errorf("embed %q = %q, want it to contain %q", title, byTitle[title], want)
		}
	}
	// The digest succeeded, and its trace says which parts did not.
	wantSpans := []string{
		"digest build > digest user service=lastfm listens=0 !last.fm down",
		"digest build > digest user service=lastfm listens=1",
		"digest build > digest user service=listenbrainz listens=0 !user is linked to a service that is not configured",
		"digest build > digest user service=lastfm listens=0 !panic: ",
		"digest build",
	}
	got := spans()
	if len(got) != len(wantSpans) {
		t.Fatalf("spans = %q", got)
	}
	for i, want := range wantSpans {
		if !strings.HasPrefix(got[i], want) {
			t.Errorf("span %d = %q, want %q", i, got[i], want)
		}
	}
}

func TestErrorEmbedLinksToProfile(t *testing.T) {
	lb := &fakeSource{errs: map[string]error{"carol": errors.New("down")}}
	d, err := newBuilder(listens.Sources{listens.ListenBrainz: lb}, []store.User{lbUser(3, "carol")}).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if e := d.Embeds[0]; e.URL != "https://listenbrainz.org/user/carol/" || e.Color != 0x808080 {
		t.Errorf("url = %q, color = %#x", e.URL, e.Color)
	}
}

func TestArtworkFailureOmitsThumbnail(t *testing.T) {
	src := &fakeSource{listens: map[string][]listens.Listen{"carol": plays(3, "S", "Artist A", 1)}}
	b := newBuilder(lastfmOnly(src), []store.User{lfmUser(3, "carol")})
	b.Artwork = fakeArt{err: errors.New("spotify down")}
	d, err := b.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	e := d.Embeds[0]
	if e.Title != "carol's plays: 3" {
		t.Errorf("title = %q", e.Title)
	}
	if e.Thumbnail != nil {
		t.Errorf("thumbnail should be omitted when the lookup fails, got %+v", e.Thumbnail)
	}
}

func TestUsersAreSorted(t *testing.T) {
	sources := listens.Sources{listens.LastFM: &fakeSource{}, listens.ListenBrainz: &fakeSource{}}
	users := []store.User{lfmUser(1, "zed"), lbUser(2, "Amy"), lfmUser(3, "bob")}
	d, err := newBuilder(sources, users).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range d.Embeds {
		got = append(got, strings.SplitN(e.Title, "'", 2)[0])
	}
	if strings.Join(got, ",") != "Amy,bob,zed" {
		t.Errorf("order = %v", got)
	}
}

func TestNoUsers(t *testing.T) {
	tests := map[string]struct {
		sources   listens.Sources
		want, not []string
	}{
		"both services": {
			sources: listens.Sources{listens.LastFM: &fakeSource{}, listens.ListenBrainz: &fakeSource{}},
			want:    []string{"`/link-lastfm`", "`/link-listenbrainz`"},
		},
		"listenbrainz only": {
			sources: listens.Sources{listens.ListenBrainz: &fakeSource{}},
			want:    []string{"`/link-listenbrainz`"},
			not:     []string{"/link-lastfm"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			d, err := newBuilder(tc.sources, nil).Build(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if len(d.Embeds) != 1 {
				t.Fatalf("unexpected digest %+v", d.Embeds)
			}
			text := d.Embeds[0].Description
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("%q should mention %s", text, w)
				}
			}
			for _, n := range tc.not {
				if strings.Contains(text, n) {
					t.Errorf("%q should not mention %s", text, n)
				}
			}
		})
	}
}

func TestUserListFailureIsAnError(t *testing.T) {
	b := newBuilder(lastfmOnly(&fakeSource{}), nil)
	b.Users = fakeUsers{err: errors.New("database down")}
	if _, err := b.Build(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
}

func TestCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newBuilder(lastfmOnly(&fakeSource{}), []store.User{lfmUser(1, "a")}).Build(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func TestLongTextIsTruncated(t *testing.T) {
	long := strings.Repeat("x", 300)
	d, err := newBuilder(lastfmOnly(&fakeSource{}), []store.User{lfmUser(1, long)}).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(d.Embeds[0].Title)); n > 256 {
		t.Fatalf("title has %d characters, Discord allows 256", n)
	}
}

func TestEscape(t *testing.T) {
	if got := Escape("*NSYNC_ `x` ~y~ |z| [a](b)"); got != "\\*NSYNC\\_ \\`x\\` \\~y\\~ \\|z\\| \\[a\\](b)" {
		t.Errorf("Escape = %q", got)
	}
	if Escape("plain text") != "plain text" {
		t.Error("plain text should be unchanged")
	}
}
