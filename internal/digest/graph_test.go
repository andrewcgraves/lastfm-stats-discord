package digest

import (
	"bytes"
	"context"
	"errors"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/golden"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
	"github.com/bwmarrin/discordgo"
)

func at(ts ...time.Time) []listens.Listen {
	var out []listens.Listen
	for _, t := range ts {
		out = append(out, listens.Listen{At: t, Track: "S", Artist: "A"})
	}
	return out
}

func TestDailyCounts(t *testing.T) {
	now := time.Date(2026, 9, 19, 12, 30, 0, 0, time.UTC)
	ls := at(
		now,                   // today isn't over: ignored
		now.Add(-time.Minute), // today
		time.Date(2026, 9, 18, 23, 59, 0, 0, time.UTC), // last full day
		time.Date(2026, 9, 12, 0, 0, 0, 0, time.UTC),   // first day of the window
		time.Date(2026, 9, 11, 23, 59, 0, 0, time.UTC), // just before the window
		time.Date(2026, 9, 15, 8, 0, 0, 0, time.UTC),   // middle
		now.Add(time.Hour*24),                          // future: ignored
	)
	days, counts := DailyCounts(ls, now, time.UTC)
	if len(days) != 7 || len(counts) != 7 {
		t.Fatalf("got %d days, %d counts", len(days), len(counts))
	}
	if !days[0].Equal(time.Date(2026, 9, 12, 0, 0, 0, 0, time.UTC)) || !days[6].Equal(time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("window = %v … %v", days[0], days[6])
	}
	if want := []float64{1, 0, 0, 1, 0, 0, 1}; !slices.Equal(counts, want) {
		t.Fatalf("counts = %v, want %v", counts, want)
	}
}

func TestDailyCountsUsesLocation(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 19, 12, 0, 0, 0, la)
	// 03:00 UTC on the 19th is still the 18th in Los Angeles.
	_, counts := DailyCounts(at(time.Date(2026, 9, 19, 3, 0, 0, 0, time.UTC)), now, la)
	if counts[6] != 1 {
		t.Fatalf("counts = %v, want the listen on the 18th (index 6)", counts)
	}
}

// daily returns counts[i] listens at noon on the i-th of the seven full days
// before fixedNow.
func daily(counts ...int) []listens.Listen {
	var out []listens.Listen
	for i, n := range counts {
		noon := time.Date(2026, 9, 12+i, 12, 0, 0, 0, time.UTC)
		for range n {
			out = append(out, at(noon)...)
		}
	}
	return out
}

func graphEmbed(t *testing.T, src *fakeSource, users ...string) (*Digest, *discordgo.MessageEmbed) {
	t.Helper()
	var linked []store.User
	for i, u := range users {
		linked = append(linked, lfmUser(int64(i+1), u))
	}
	b := newBuilder(lastfmOnly(src), linked)
	b.Graph = true
	d, err := b.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Files) != 1 {
		t.Fatalf("got %d files, want the graph", len(d.Files))
	}
	return d, d.Embeds[len(d.Embeds)-1]
}

func TestActivityGraphGolden(t *testing.T) {
	src := &fakeSource{
		listens: map[string][]listens.Listen{
			"alice": daily(62, 48, 31, 44, 38, 52, 71),
			"bob_b": daily(12, 0, 25, 29, 33, 18, 9),
			"carol": daily(84, 91, 40, 37, 55, 46, 68),
			"quiet": nil,
		},
		errs: map[string]error{"broken": errors.New("down")},
	}
	_, e := graphEmbed(t, src, "alice", "bob_b", "broken", "carol", "quiet")
	golden.Assert(t, "graph_embed.golden.json", e)
}

func TestActivityGraphDrawsEveryLineInItsKeyColor(t *testing.T) {
	src := &fakeSource{listens: map[string][]listens.Listen{
		"alice": daily(62, 48, 31, 44, 38, 52, 71),
		"bob":   daily(12, 0, 25, 29, 33, 18, 9),
		"carol": daily(0, 0, 0, 0, 0, 0, 1200),
	}}
	d, _ := graphEmbed(t, src, "alice", "bob", "carol")
	img, err := png.Decode(bytes.NewReader(d.Files[0].Data))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[color.RGBA]int{}
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			seen[color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)]++
		}
	}
	for name, c := range map[string]color.RGBA{
		"alice (blue)": {0x55, 0xac, 0xee, 0xff},
		"bob (yellow)": {0xfd, 0xcb, 0x58, 0xff},
		"carol (red)":  {0xdd, 0x2e, 0x44, 0xff},
	} {
		if seen[c] < 500 {
			t.Errorf("%s: only %d pixels of its color", name, seen[c])
		}
	}
	if green := (color.RGBA{0x78, 0xb1, 0x59, 0xff}); seen[green] != 0 {
		t.Errorf("found %d pixels of the fourth color with three users", seen[green])
	}
}

func TestActivityGraphChartsTheMostActiveUsers(t *testing.T) {
	src := &fakeSource{listens: map[string][]listens.Listen{}}
	var users []string
	for i := range 10 {
		name := string(rune('a' + i))
		users = append(users, name)
		src.listens[name] = daily(i + 1)
	}
	_, e := graphEmbed(t, src, users...)
	// a and b played least, so c to j get the eight colors in that order.
	key, rest, _ := strings.Cut(e.Description, "\n")
	want := "🟤 **j** 10|⚪ **i** 9|🟠 **h** 8|🟣 **g** 7|🟢 **f** 6|🔴 **e** 5|🟡 **d** 4|🔵 **c** 3"
	if got := strings.NewReplacer("\u00a0", " ", "\u2003", "|").Replace(key); got != want {
		t.Errorf("key = %s\nwant  %s", got, want)
	}
	if got := strings.ReplaceAll(rest, "\u00a0", " "); got != "Not charted: b 2, a 1" {
		t.Errorf("rest = %q", got)
	}
}

// The graph's first day starts before the week the user embeds cover. Its
// listens must reach the graph without changing the embed's play count.
func TestActivityGraphCoversItsWholeFirstDay(t *testing.T) {
	src := &fakeSource{listens: map[string][]listens.Listen{"alice": at(
		time.Date(2026, 9, 12, 0, 30, 0, 0, time.UTC), // first day, before the 7×24h week
		time.Date(2026, 9, 14, 9, 0, 0, 0, time.UTC),
		fixedNow.Add(-time.Hour), // today: in the week, not in the graph
	)}}
	d, e := graphEmbed(t, src, "alice")
	if want := time.Date(2026, 9, 12, 0, 0, 0, 0, time.UTC); !src.from.Equal(want) {
		t.Errorf("fetched from %v, want %v", src.from, want)
	}
	if got := d.Embeds[0].Title; got != "alice's plays: 2" {
		t.Errorf("user embed title = %q", got)
	}
	if want := "🔵\u00a0**alice**\u00a02"; e.Description != want {
		t.Errorf("key = %q, want %q", e.Description, want)
	}
}

func TestActivityGraphReusesTheWeeksListens(t *testing.T) {
	lfm := &fakeSource{listens: map[string][]listens.Listen{
		"alice": at(fixedNow.Add(-time.Hour), fixedNow.Add(-26*time.Hour), fixedNow.Add(-26*time.Hour)),
	}}
	lb := &fakeSource{listens: map[string][]listens.Listen{
		"bob": at(fixedNow.Add(-3 * 24 * time.Hour)),
	}}
	sources := listens.Sources{listens.LastFM: lfm, listens.ListenBrainz: lb}
	b := newBuilder(sources, []store.User{lfmUser(1, "alice"), lbUser(2, "bob")})
	b.Graph = true
	d, err := b.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Files) != 1 {
		t.Fatalf("got %d files", len(d.Files))
	}
	if !bytes.HasPrefix(d.Files[0].Data, []byte("\x89PNG")) {
		t.Fatal("graph is not a PNG")
	}
	last := d.Embeds[len(d.Embeds)-1]
	if last.Title != "Plays per day" || last.Image == nil || last.Image.URL != "attachment://"+d.Files[0].Name {
		t.Fatalf("graph embed = %+v", last)
	}
	if msgs := d.Messages(); len(msgs[len(msgs)-1].Files) != 1 {
		t.Fatal("graph file should be attached to the message with its embed")
	}
	if len(lfm.calls) != 1 || len(lb.calls) != 1 {
		t.Fatalf("each user should be fetched once, got %v and %v", lfm.calls, lb.calls)
	}
}

func TestActivityGraphSkipsFailedUsers(t *testing.T) {
	src := &fakeSource{
		listens: map[string][]listens.Listen{"broken": at(fixedNow.Add(-time.Hour))},
		errs:    map[string]error{"broken": errors.New("down")},
	}
	b := newBuilder(lastfmOnly(src), []store.User{lfmUser(1, "broken")})
	b.Graph = true
	d, err := b.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Files) != 0 || len(d.Embeds) != 1 {
		t.Fatalf("a failed fetch must not be drawn, got %d files and %d embeds", len(d.Files), len(d.Embeds))
	}
}

func TestActivityGraphSkippedWhenNothingToDraw(t *testing.T) {
	b := newBuilder(lastfmOnly(&fakeSource{}), []store.User{lfmUser(1, "quiet")})
	b.Graph = true
	d, err := b.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Files) != 0 || len(d.Embeds) != 1 {
		t.Fatalf("expected no graph, got %d files and %d embeds", len(d.Files), len(d.Embeds))
	}
}
