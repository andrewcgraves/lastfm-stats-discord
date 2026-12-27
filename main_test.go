package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/listenstest"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/pgtest"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
)

const scan = `{"Items":[
	{"discordID":{"N":"2"},"lastFMName":{"S":"bob"}},
	{"discordID":{"N":"1"},"listenBrainzName":{"S":"alice"}},
	{"discordID":{"N":"3"},"lastFMName":{"S":" "}}
],"Count":3,"ScannedCount":3}`

func TestImportDynamo(t *testing.T) {
	file := filepath.Join(t.TempDir(), "links.json")
	if err := os.WriteFile(file, []byte(scan), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func(ctx context.Context, dbURL string, out *bytes.Buffer) error{
		"from a file": func(ctx context.Context, dbURL string, out *bytes.Buffer) error {
			return importDynamo(ctx, dbURL, file, strings.NewReader("not read"), out)
		},
		"from stdin": func(ctx context.Context, dbURL string, out *bytes.Buffer) error {
			return importDynamo(ctx, dbURL, "-", strings.NewReader(scan), out)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dbURL := pgtest.URL(t)
			ctx := context.Background()
			var out bytes.Buffer
			if err := run(ctx, dbURL, &out); err != nil {
				t.Fatal(err)
			}
			if want := "imported 2 links; kept 0 existing links; skipped 1 items with no name\n"; out.String() != want {
				t.Errorf("output %q, want %q", out.String(), want)
			}

			out.Reset()
			if err := run(ctx, dbURL, &out); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(out.String(), "imported 0 links; kept 2 existing links") {
				t.Errorf("a second run should add nothing, got %q", out.String())
			}

			db, err := store.Open(ctx, dbURL)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			got, err := db.Users(ctx)
			if err != nil {
				t.Fatal(err)
			}
			want := []store.User{
				{DiscordID: 1, Account: listenstest.Account(listens.ListenBrainz, "alice")},
				{DiscordID: 2, Account: listenstest.Account(listens.LastFM, "bob")},
			}
			if !slices.Equal(got, want) {
				t.Fatalf("got %+v\nwant %+v", got, want)
			}
		})
	}
}

// discordgo's errors print the URL it called, and that holds a token.
func TestLogsLeaveOutRequestURLs(t *testing.T) {
	var out bytes.Buffer
	newLogger(&out, slog.LevelInfo).Error("deferring interaction response",
		"err", &url.Error{Op: "Post", URL: "https://discord.test/interactions/1/s3cret/callback", Err: io.EOF})
	if got := out.String(); strings.Contains(got, "s3cret") || !strings.Contains(got, `err="Post: EOF"`) {
		t.Fatalf("log line = %s", got)
	}
}
