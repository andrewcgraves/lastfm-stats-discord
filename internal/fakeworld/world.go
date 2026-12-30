// Package fakeworld is everything outside the bot's container: a strict fake
// of Discord (REST and gateway) and fakes of the listening services, behind an
// HTTPS proxy. The bot needs no test seam, because it already honours
// HTTPS_PROXY and SSL_CERT_FILE. cmd/verify runs the world and drives it.
//
// The fake Discord answers a request the real one would refuse with the same
// kind of 4xx, and records it as a Violation. Unlisted hosts and routes are
// violations too, so a bot that starts to use a new one fails until the world
// learns about it.
package fakeworld

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Config is what the world and the bot must agree on.
type Config struct {
	Authority  *Authority
	Token      string // the only bot token Discord accepts
	ChannelID  string // the bot's default channel, #music
	LastFMKey  string // the only Last.fm API key that works
	BotHealthz string // the bot's health endpoint, which the host cannot reach
}

// Identities in the fake Discord.
const (
	applicationID = "800000000000000001"
	guildID       = "800000000000000002"
	guildName     = "Verification Guild"
	ownerAboutMe  = "Posts what everyone listened to."
)

// Fault is a failure the world can act out.
type Fault string

const (
	// FaultGateway drops every gateway connection and refuses new ones.
	FaultGateway Fault = "gateway"
	// FaultLostReply stores the next message posted to a channel, then drops
	// the connection without answering. It clears itself after that message.
	FaultLostReply Fault = "lost-reply"
)

// Violation is something the bot did that the real services would refuse.
type Violation struct {
	At     time.Time `json:"at"`
	Where  string    `json:"where"`
	Detail string    `json:"detail"`
}

// Event is one line of the world's traffic log.
type Event struct {
	At     time.Time `json:"at"`
	Host   string    `json:"host"`
	What   string    `json:"what"`
	Status int       `json:"status,omitempty"`
}

// Snapshot is the state of the world at one moment.
type Snapshot struct {
	BotOnline       bool           `json:"bot_online"`
	Identifies      int            `json:"identifies"`
	Resumes         int            `json:"resumes"`
	Heartbeats      int            `json:"heartbeats"`
	Presence        string         `json:"presence"`
	AboutMe         string         `json:"about_me"`
	GuildCommands   []Command      `json:"guild_commands"`
	GlobalCommands  []Command      `json:"global_commands"`
	GlobalOverwrite bool           `json:"global_overwrite"` // the bot has set the global commands
	Channels        []Channel      `json:"channels"`
	Faults          map[Fault]bool `json:"faults"`
	Violations      []Violation    `json:"violations"`
	Traffic         []Event        `json:"traffic"`
}

// World is a running fake. Create it with New.
type World struct {
	cfg Config

	mu           sync.Mutex
	lastID       int
	aboutMe      string
	presence     string
	commands     map[string][]Command // by guild ID; "" holds the global ones
	messages     []*Message
	files        map[string][]byte // by attachment ID
	channels     []Channel
	deleted      map[string]bool // by channel ID
	interactions []*Interaction
	sessions     map[string]*session
	online       *session
	faults       map[Fault]bool
	identifies   int
	resumes      int
	heartbeats   int
	violations   []Violation
	traffic      []Event
}

// New returns a world nobody has touched yet.
func New(cfg Config) *World {
	return &World{
		cfg:      cfg,
		aboutMe:  ownerAboutMe,
		commands: map[string][]Command{},
		files:    map[string][]byte{},
		channels: startingChannels(cfg.ChannelID),
		deleted:  map[string]bool{},
		sessions: map[string]*session{},
		faults:   map[Fault]bool{},
	}
}

// Serve runs the proxy the bot uses and the control API the driver uses. It
// returns when ctx is cancelled or a listener fails.
func (w *World) Serve(ctx context.Context, proxy, control net.Listener) error {
	inside := newTunnels()
	servers := []struct {
		srv *http.Server
		ln  net.Listener
	}{
		{&http.Server{Handler: w.proxyHandler(inside), ReadHeaderTimeout: 10 * time.Second}, proxy},
		{&http.Server{Handler: w.siteHandler(), ReadHeaderTimeout: 10 * time.Second}, inside},
		{&http.Server{Handler: w.controlHandler(), ReadHeaderTimeout: 10 * time.Second}, control},
	}
	failed := make(chan error, len(servers))
	for _, s := range servers {
		go func() { failed <- s.srv.Serve(s.ln) }()
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-failed:
	}
	for _, s := range servers {
		err = errors.Join(err, s.srv.Close())
	}
	w.dropGateway()
	return err
}

// snapshot copies the state. Slices are cloned because callers encode them
// after the lock is released.
func (w *World) snapshot() Snapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, overwritten := w.commands[""]
	faults := map[Fault]bool{FaultGateway: w.faults[FaultGateway], FaultLostReply: w.faults[FaultLostReply]}
	return Snapshot{
		BotOnline:       w.online != nil,
		Identifies:      w.identifies,
		Resumes:         w.resumes,
		Heartbeats:      w.heartbeats,
		Presence:        w.presence,
		AboutMe:         w.aboutMe,
		GuildCommands:   slices.Clone(w.commands[guildID]),
		GlobalCommands:  slices.Clone(w.commands[""]),
		GlobalOverwrite: overwritten,
		Channels:        slices.Clone(w.channels),
		Faults:          faults,
		Violations:      slices.Clone(w.violations),
		Traffic:         slices.Clone(w.traffic),
	}
}

// setFault turns f on or off.
func (w *World) setFault(f Fault, on bool) error {
	if f != FaultGateway && f != FaultLostReply {
		return fmt.Errorf("the world has no fault %q; it has %s and %s", f, FaultGateway, FaultLostReply)
	}
	w.mu.Lock()
	w.faults[f] = on
	w.mu.Unlock()
	if f == FaultGateway && on {
		w.dropGateway()
	}
	return nil
}

// violate records something the real service would refuse.
func (w *World) violate(where, format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.violateLocked(where, format, args...)
}

func (w *World) violateLocked(where, format string, args ...any) {
	w.violations = append(w.violations, Violation{At: time.Now(), Where: where, Detail: fmt.Sprintf(format, args...)})
}

// note adds a line to the traffic log.
func (w *World) note(host, what string, status int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.traffic = append(w.traffic, Event{At: time.Now(), Host: host, What: what, Status: status})
}

// nextIDLocked returns a new ID shaped like Discord's.
func (w *World) nextIDLocked() string {
	w.lastID++
	return strconv.Itoa(900000000000000000 + w.lastID)
}
