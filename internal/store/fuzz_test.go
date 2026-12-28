package store

import (
	"encoding/json"
	"strings"
	"testing"
)

// Every item in a scan is either imported or counted as skipped, and no input
// makes the importer panic.
func FuzzParseDynamoScan(f *testing.F) {
	f.Add(`{"Items":[{"discordID":{"N":"1"},"lastFMName":{"S":"alice"}},{"discordID":{"N":"2"}}]}`)
	f.Add(`{"Items":[{"discordID":{"N":"3"},"lastFMName":{"S":" "},"listenBrainzName":{"S":"bob"}}]}`)
	f.Add(`{"Items":[null]}`)
	f.Add(`{"Items":null}`)
	f.Fuzz(func(t *testing.T, in string) {
		users, skipped, err := ParseDynamoScan(strings.NewReader(in))
		if err != nil {
			return
		}
		var scan struct{ Items []json.RawMessage }
		if err := json.NewDecoder(strings.NewReader(in)).Decode(&scan); err != nil {
			t.Fatal(err)
		}
		if len(users)+skipped != len(scan.Items) {
			t.Fatalf("%d links and %d skipped from %d items", len(users), skipped, len(scan.Items))
		}
		for _, u := range users {
			if u.Name() == "" || u.Name() != strings.TrimSpace(u.Name()) {
				t.Fatalf("imported the name %q", u.Name())
			}
		}
	})
}
