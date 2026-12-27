package store

import (
	"slices"
	"strings"
	"testing"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/listenstest"
)

func TestParseDynamoScan(t *testing.T) {
	scan := `{"Items":[
		{"discordID":{"N":"123456789012345678"},"lastFMName":{"S":"alice"}},
		{"discordID":{"N":"2"},"lastFMName":{"S":"  "}},
		{"discordID":{"N":"4"},"listenBrainzName":{"S":"carol"}},
		{"discordID":{"N":"3"},"lastFMName":{"S":" bob "}},
		{"discordID":{"N":"5"},"lastFMName":{"S":"dave"},"listenBrainzName":{"S":"dave-lb"}},
		{"discordID":{"N":"6"}}
	],"Count":6,"ScannedCount":6,"ConsumedCapacity":null}`

	users, skipped, err := ParseDynamoScan(strings.NewReader(scan))
	if err != nil {
		t.Fatal(err)
	}
	want := []User{
		{DiscordID: 123456789012345678, Account: listenstest.Account(listens.LastFM, "alice")},
		{DiscordID: 4, Account: listenstest.Account(listens.ListenBrainz, "carol")},
		{DiscordID: 3, Account: listenstest.Account(listens.LastFM, "bob")},  // trimmed
		{DiscordID: 5, Account: listenstest.Account(listens.LastFM, "dave")}, // both set: Last.fm wins
	}
	if !slices.Equal(users, want) {
		t.Fatalf("got %+v\nwant %+v", users, want)
	}
	if skipped != 2 {
		t.Errorf("skipped = %d, want 2 (the blank and the missing name)", skipped)
	}
}

func TestParseDynamoScanRejectsOtherInput(t *testing.T) {
	for name, in := range map[string]string{
		"malformed JSON":    `{"Items":[`,
		"empty input":       ``,
		"not a scan":        `{"Table":{"TableName":"links"}}`,
		"items not a list":  `{"Items":{}}`,
		"non-numeric id":    `{"Items":[{"discordID":{"S":"alice"},"lastFMName":{"S":"alice"}}]}`,
		"id out of range":   `{"Items":[{"discordID":{"N":"99999999999999999999"},"lastFMName":{"S":"a"}}]}`,
		"name not a string": `{"Items":[{"discordID":{"N":"1"},"lastFMName":{"S":5}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := ParseDynamoScan(strings.NewReader(in)); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestParseDynamoScanEmptyTable(t *testing.T) {
	users, skipped, err := ParseDynamoScan(strings.NewReader(`{"Items":[],"Count":0}`))
	if err != nil || len(users) != 0 || skipped != 0 {
		t.Fatalf("got %v, %d, %v; want nothing and no error", users, skipped, err)
	}
}
