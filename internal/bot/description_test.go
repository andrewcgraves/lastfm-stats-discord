package bot

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestShowVersion(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct {
		name, version, before string
		after                 string // empty: no PATCH
		wantErr               bool
	}{
		{name: "adds a line under the owner's text", version: sha, before: "Weekly listening stats.", after: "Weekly listening stats.\n\nVersion: 0123456"},
		{name: "replaces the old version", version: "v2", before: "Weekly listening stats.\n\nVersion: v1\n", after: "Weekly listening stats.\n\nVersion: v2"},
		{name: "empty About Me", version: "v1", before: "", after: "Version: v1"},
		{name: "already current", version: "v1", before: "Stats.\n\nVersion: v1"},
		{name: "keeps a version line that is not last", version: "v2", before: "Version: v1\nmore text", after: "Version: v1\nmore text\n\nVersion: v2"},
		{name: "too long to add", version: "v1", before: strings.Repeat("x", 395), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.bot.version = tc.version
			app, _ := json.Marshal(map[string]string{"id": "app-1", "description": tc.before})
			h.discord.respond = func(recorded) (int, string) { return http.StatusOK, string(app) }

			err := h.bot.showVersion()
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error: %v", err, tc.wantErr)
			}
			reqs := h.discord.all()
			if reqs[0].Method != http.MethodGet || reqs[0].Path != "/applications/@me" {
				t.Errorf("first request = %s %s, want GET /applications/@me", reqs[0].Method, reqs[0].Path)
			}
			if tc.after == "" {
				if len(reqs) != 1 {
					t.Fatalf("want no update, got %+v", reqs[1:])
				}
				return
			}
			if len(reqs) != 2 || reqs[1].Method != http.MethodPatch || reqs[1].Path != "/applications/@me" {
				t.Fatalf("want one PATCH /applications/@me, got %+v", reqs)
			}
			if got := decode(t, reqs[1])["description"]; got != tc.after {
				t.Errorf("description = %q, want %q", got, tc.after)
			}
		})
	}
}
