package digest

import (
	"context"
	"errors"
	"testing"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/golden"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
)

func TestWeeklyDigestGolden(t *testing.T) {
	lastfm := &fakeSource{
		listens: map[string][]listens.Listen{
			"alice": concat(
				plays(4, "Song_One", "Artist A", 1),
				plays(3, "*Two*", "Artist B", 2),
				plays(2, "Three [live]", "Artist A", 3),
				plays(2, "Four", "Artist C", 4),
				plays(1, "Five", "Artist D", 5),
				plays(1, "Six", "Artist E", 6),
				plays(1, "Seven", "Artist F", 7),
			),
			"quiet": nil,
		},
		errs: map[string]error{"broken": errors.New("last.fm is down")},
	}
	listenbrainz := &fakeSource{listens: map[string][]listens.Listen{
		"Carol": concat(plays(2, "Solo", "Artist Z", 1), plays(1, "Other", "Artist A", 9)),
	}}
	sources := listens.Sources{listens.LastFM: lastfm, listens.ListenBrainz: listenbrainz}
	users := []store.User{
		lfmUser(444, "quiet"),
		lbUser(333, "Carol"),
		lfmUser(222, "broken"),
		lfmUser(111, "alice"),
	}

	d, err := newBuilder(sources, users).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, "weekly_digest.golden.json", d.Messages())
}

func TestEmptyDigestGolden(t *testing.T) {
	sources := listens.Sources{listens.LastFM: &fakeSource{}, listens.ListenBrainz: &fakeSource{}}
	d, err := newBuilder(sources, nil).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, "empty_digest.golden.json", d.Messages())
}
