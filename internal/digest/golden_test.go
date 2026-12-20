package digest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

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
	assertGolden(t, "weekly_digest.golden.json", d.Messages())
}

func TestEmptyDigestGolden(t *testing.T) {
	sources := listens.Sources{listens.LastFM: &fakeSource{}, listens.ListenBrainz: &fakeSource{}}
	d, err := newBuilder(sources, nil).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assertGolden(t, "empty_digest.golden.json", d.Messages())
}

func assertGolden(t *testing.T, name string, v any) {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (create it with `make golden`)", err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Errorf("%s is out of date. If the change is intended, run `make golden` and review the diff.\ngot:\n%s\nwant:\n%s", path, buf.Bytes(), want)
	}
}
