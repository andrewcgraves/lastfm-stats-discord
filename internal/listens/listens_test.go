package listens_test

import (
	"testing"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
)

func TestNewAccount(t *testing.T) {
	for _, tc := range []struct {
		service listens.Service
		name    string
		url     string // "" means NewAccount must fail
	}{
		{listens.LastFM, "alice", "https://www.last.fm/user/alice"},
		{listens.ListenBrainz, "a/b c", "https://listenbrainz.org/user/a%2Fb%20c/"},
		{listens.LastFM, "", ""},
		{listens.ListenBrainz, " \t", ""},
		{"myspace", "alice", ""},
		{"", "alice", ""},
	} {
		a, err := listens.NewAccount(tc.service, tc.name)
		if tc.url == "" {
			if err == nil {
				t.Errorf("NewAccount(%q, %q) should fail", tc.service, tc.name)
			}
			continue
		}
		if err != nil {
			t.Errorf("NewAccount(%q, %q): %v", tc.service, tc.name, err)
		}
		if a.Service() != tc.service || a.Name() != tc.name || a.ProfileURL() != tc.url {
			t.Errorf("got %s %s %s, want %s %s %s", a.Service(), a.Name(), a.ProfileURL(), tc.service, tc.name, tc.url)
		}
	}
}
