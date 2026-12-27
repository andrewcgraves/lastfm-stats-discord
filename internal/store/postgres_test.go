package store

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/listenstest"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/pgtest"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/tracetest"
	"github.com/jackc/pgx/v5"
)

func open(t *testing.T, databaseURL string) *Postgres {
	t.Helper()
	p, err := Open(context.Background(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func users(t *testing.T, p *Postgres) []User {
	t.Helper()
	got, err := p.Users(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestUsersRoundTrip(t *testing.T) {
	p := open(t, pgtest.URL(t))
	ctx := context.Background()
	if got := users(t, p); len(got) != 0 {
		t.Fatalf("a new database should have no links, got %+v", got)
	}
	for _, u := range []User{
		{DiscordID: 123456789012345678, Account: listenstest.Account(listens.LastFM, "alice")},
		{DiscordID: 4, Account: listenstest.Account(listens.ListenBrainz, "carol")},
		{DiscordID: 3, Account: listenstest.Account(listens.LastFM, "bob")},
	} {
		if err := p.LinkUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	want := []User{
		{DiscordID: 3, Account: listenstest.Account(listens.LastFM, "bob")},
		{DiscordID: 4, Account: listenstest.Account(listens.ListenBrainz, "carol")},
		{DiscordID: 123456789012345678, Account: listenstest.Account(listens.LastFM, "alice")},
	}
	if got := users(t, p); !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestLinkUserReplacesPreviousLink(t *testing.T) {
	p := open(t, pgtest.URL(t))
	ctx := context.Background()
	if err := p.LinkUser(ctx, User{DiscordID: 1, Account: listenstest.Account(listens.LastFM, "alice")}); err != nil {
		t.Fatal(err)
	}
	if err := p.LinkUser(ctx, User{DiscordID: 1, Account: listenstest.Account(listens.ListenBrainz, "alice-lb")}); err != nil {
		t.Fatal(err)
	}
	want := []User{{DiscordID: 1, Account: listenstest.Account(listens.ListenBrainz, "alice-lb")}}
	if got := users(t, p); !slices.Equal(got, want) {
		t.Fatalf("got %+v, want only the newest link %+v", got, want)
	}
}

// The table accepts a name of only spaces, but nobody can have one.
func TestUsersSkipsAnUnusableLink(t *testing.T) {
	url := pgtest.URL(t)
	p := open(t, url)
	alice := User{DiscordID: 1, Account: listenstest.Account(listens.LastFM, "alice")}
	if err := p.LinkUser(t.Context(), alice); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, url, "INSERT INTO links (discord_id, service, name) VALUES (2, 'lastfm', ' ')")
	if got := users(t, p); !slices.Equal(got, []User{alice}) {
		t.Fatalf("got %+v, want only %+v", got, alice)
	}
}

func TestImportKeepsExistingLinks(t *testing.T) {
	p := open(t, pgtest.URL(t))
	ctx := context.Background()
	// Linked in the new database before the import ran.
	if err := p.LinkUser(ctx, User{DiscordID: 1, Account: listenstest.Account(listens.ListenBrainz, "new")}); err != nil {
		t.Fatal(err)
	}
	exported := []User{
		{DiscordID: 1, Account: listenstest.Account(listens.LastFM, "old")},
		{DiscordID: 2, Account: listenstest.Account(listens.LastFM, "bob")},
		{DiscordID: 5, Account: listenstest.Account(listens.ListenBrainz, "eve")},
	}
	added, err := p.Import(ctx, exported)
	if err != nil || added != 2 {
		t.Fatalf("Import added %d, %v; want 2 (user 1 is already linked)", added, err)
	}
	if added, err := p.Import(ctx, exported); err != nil || added != 0 {
		t.Fatalf("a second import added %d, %v; want 0", added, err)
	}
	want := []User{
		{DiscordID: 1, Account: listenstest.Account(listens.ListenBrainz, "new")},
		{DiscordID: 2, Account: listenstest.Account(listens.LastFM, "bob")},
		{DiscordID: 5, Account: listenstest.Account(listens.ListenBrainz, "eve")},
	}
	if got := users(t, p); !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestPing(t *testing.T) {
	p := open(t, pgtest.URL(t))
	if err := p.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// The bot starts while the database is down, then works once it is back.
func TestTableCreatedOnceDatabaseIsUsable(t *testing.T) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping a test that needs Postgres")
	}
	// The schema doesn't exist yet, so nothing can be created in it.
	schema := pgtest.Unused(t, base)
	p := open(t, pgtest.WithSearchPath(t, base, schema))
	ctx := context.Background()
	u := User{DiscordID: 1, Account: listenstest.Account(listens.LastFM, "alice")}
	if err := p.LinkUser(ctx, u); err == nil {
		t.Fatal("expected an error while the database is unusable")
	}

	pgtest.Exec(t, base, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize())
	if err := p.LinkUser(ctx, u); err != nil {
		t.Fatalf("the store should retry creating its table: %v", err)
	}
	if got := users(t, p); !slices.Equal(got, []User{u}) {
		t.Fatalf("got %+v, want %+v", got, u)
	}
}

func TestOpenDoesNotNeedTheDatabase(t *testing.T) {
	spans := tracetest.Record(t)
	p := open(t, "postgres://postgres@127.0.0.1:1/postgres?sslmode=disable")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Ping(ctx); err == nil {
		t.Fatal("Ping should fail when nothing is listening")
	}
	if _, err := p.Users(ctx); err == nil {
		t.Fatal("Users should fail when nothing is listening")
	}
	if got := spans(); len(got) != 1 || !strings.HasPrefix(got[0], "store users !creating links table: ") {
		t.Errorf("spans = %q, want one failed read", got)
	}
}
