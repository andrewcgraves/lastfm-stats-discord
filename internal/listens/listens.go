// Package listens is the shared domain of the bot: the listening services a
// member can link, and the raw listens each service reports.
package listens

import (
	"context"
	"errors"
	"net/url"
	"time"
)

// Service identifies a listening service.
type Service string

const (
	LastFM       Service = "lastfm"
	ListenBrainz Service = "listenbrainz"
)

// Label is the service's display name.
func (s Service) Label() string {
	switch s {
	case LastFM:
		return "Last.fm"
	case ListenBrainz:
		return "ListenBrainz"
	}
	return string(s)
}

// ProfileURL links to name's public profile on the service.
func (s Service) ProfileURL(name string) string {
	switch s {
	case LastFM:
		return "https://www.last.fm/user/" + url.PathEscape(name)
	case ListenBrainz:
		return "https://listenbrainz.org/user/" + url.PathEscape(name) + "/"
	}
	return ""
}

// Listen is one play of a track.
type Listen struct {
	At     time.Time
	Track  string
	Artist string
}

// ErrUserNotFound means the service does not know the requested user.
var ErrUserNotFound = errors.New("user not found")

// Source reads listening history from one service.
type Source interface {
	// Lookup returns the service's canonical spelling of name, or an error
	// wrapping ErrUserNotFound.
	Lookup(ctx context.Context, name string) (string, error)
	// Listens returns every listen with At in [from, to]. Order is not
	// guaranteed. Now-playing entries are excluded.
	Listens(ctx context.Context, name string, from, to time.Time) ([]Listen, error)
}

// Sources holds the configured services. Only configured services are present.
type Sources map[Service]Source
