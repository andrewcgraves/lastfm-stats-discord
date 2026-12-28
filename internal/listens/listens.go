// Package listens is the shared domain of the bot: the listening services a
// member can link, and the raw listens each service reports.
package listens

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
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

// Account is one user's account on one service. NewAccount is the only way to
// fill one in, so an Account has a known service and a name. The zero Account
// is not usable.
type Account struct {
	service Service
	name    string
}

// NewAccount returns the account called name on service. It fails on a service
// this package does not define and on a blank name.
func NewAccount(service Service, name string) (Account, error) {
	switch service {
	case LastFM, ListenBrainz:
	default:
		return Account{}, fmt.Errorf("unknown service %q", service)
	}
	if strings.TrimSpace(name) == "" {
		return Account{}, fmt.Errorf("%s account has no name", service.Label())
	}
	return Account{service: service, name: name}, nil
}

// Service is the service the account is on.
func (a Account) Service() Service { return a.service }

// Name is the account's username on its service.
func (a Account) Name() string { return a.name }

// ProfileURL links to the account's public profile.
func (a Account) ProfileURL() string {
	switch a.service {
	case LastFM:
		return "https://www.last.fm/user/" + url.PathEscape(a.name)
	case ListenBrainz:
		return "https://listenbrainz.org/user/" + url.PathEscape(a.name) + "/"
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
