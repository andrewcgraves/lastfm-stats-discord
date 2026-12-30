package bot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/digest"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/listenstest"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/tracetest"
	"github.com/bwmarrin/discordgo"
)

// fakeDiscord stands in for the Discord REST API. It records every request and
// answers through respond, which defaults to 200 with a minimal message body.
type fakeDiscord struct {
	mu       sync.Mutex
	requests []recorded
	respond  func(r recorded) (int, string)
}

type recorded struct {
	Method string
	Path   string
	Query  string
	Body   string
}

func (f *fakeDiscord) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}
	r := recorded{Method: req.Method, Path: strings.TrimPrefix(req.URL.Path, "/api/v"+discordgo.APIVersion), Query: req.URL.RawQuery, Body: string(body)}
	f.mu.Lock()
	f.requests = append(f.requests, r)
	respond := f.respond
	f.mu.Unlock()

	status, out := http.StatusOK, `{"id":"1"}`
	if respond != nil {
		status, out = respond(r)
	}
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "application/json")
	rec.WriteHeader(status)
	rec.WriteString(out)
	resp := rec.Result()
	resp.Request = req
	return resp, nil
}

func (f *fakeDiscord) all() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recorded(nil), f.requests...)
}

type fakeStore struct {
	mu       sync.Mutex
	linked   []store.User
	channels map[store.Feed]string
	err      error
	// failReads makes that many Channels calls fail before one succeeds.
	failReads int
}

func (f *fakeStore) LinkUser(_ context.Context, u store.User) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.linked = append(f.linked, u)
	return nil
}

func (f *fakeStore) Users(context.Context) ([]store.User, error) { return nil, nil }

func (f *fakeStore) SetChannel(_ context.Context, feed store.Feed, channelID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if f.channels == nil {
		f.channels = map[store.Feed]string{}
	}
	f.channels[feed] = channelID
	return nil
}

func (f *fakeStore) Channels(context.Context) (map[store.Feed]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if f.failReads > 0 {
		f.failReads--
		return nil, errors.New("database down")
	}
	return maps.Clone(f.channels), nil
}

// fakeSource answers Lookup with canonical, or err.
type fakeSource struct {
	canonical string
	err       error
}

func (f *fakeSource) Lookup(context.Context, string) (string, error) { return f.canonical, f.err }

func (f *fakeSource) Listens(context.Context, string, time.Time, time.Time) ([]listens.Listen, error) {
	return nil, nil
}

type fakeDigest struct {
	mu    sync.Mutex
	calls int
	fn    func(call int) (*digest.Digest, error)
}

func (f *fakeDigest) Build(context.Context) (*digest.Digest, error) {
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.mu.Unlock()
	return f.fn(n)
}

func digestWith(n int) *digest.Digest {
	d := &digest.Digest{}
	for range n {
		d.Embeds = append(d.Embeds, &discordgo.MessageEmbed{Title: "user", Description: "stats"})
	}
	return d
}

type harness struct {
	bot     *Bot
	discord *fakeDiscord
	store   *fakeStore
	digest  *fakeDigest
	sources map[listens.Service]*fakeSource
}

// newHarness runs a bot with both services configured.
func newHarness(t *testing.T) *harness {
	return newHarnessWith(t, listens.LastFM, listens.ListenBrainz)
}

func newHarnessWith(t *testing.T, services ...listens.Service) *harness {
	t.Helper()
	h := &harness{
		discord: &fakeDiscord{},
		store:   &fakeStore{},
		digest:  &fakeDigest{fn: func(int) (*digest.Digest, error) { return digestWith(1), nil }},
		sources: map[listens.Service]*fakeSource{},
	}
	sources := listens.Sources{}
	for _, svc := range services {
		h.sources[svc] = &fakeSource{canonical: "Alice"}
		sources[svc] = h.sources[svc]
	}
	b, err := New(Options{
		Token:     "test-token",
		ChannelID: "chan-1",
		Digest:    h.digest,
		Store:     h.store,
		Sources:   sources,
		Log:       slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	b.s.Client = &http.Client{Transport: h.discord}
	t.Cleanup(b.cancel)
	h.bot = b
	return h
}

// setGateway puts the session in the state discordgo leaves it in after a
// connect (or a disconnect) and a heartbeat ACK at ack.
func (h *harness) setGateway(connected bool, ack time.Time) {
	h.bot.s.Lock()
	defer h.bot.s.Unlock()
	h.bot.s.DataReady = connected
	h.bot.s.LastHeartbeatAck = ack.UTC()
}

func command(name string, opts ...*discordgo.ApplicationCommandInteractionDataOption) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID:      "int-1",
		AppID:   "app-1",
		Token:   "itok",
		Type:    discordgo.InteractionApplicationCommand,
		GuildID: "guild-1",
		Member:  &discordgo.Member{User: &discordgo.User{ID: "555"}},
		Data:    discordgo.ApplicationCommandInteractionData{Name: name, Options: opts},
	}}
}

func usernameOpt(name, v string) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{
		Name: name, Type: discordgo.ApplicationCommandOptionString, Value: v,
	}
}

var linkCases = []struct {
	service         listens.Service
	command, option string
	label           string
}{
	{listens.LastFM, "link-lastfm", "lastfm-username", "Last.fm"},
	{listens.ListenBrainz, "link-listenbrainz", "listenbrainz-username", "ListenBrainz"},
}

const (
	callbackPath = "/interactions/int-1/itok/callback"
	originalPath = "/webhooks/app-1/itok/messages/@original"
	followupPath = "/webhooks/app-1/itok"
)

// decode parses a JSON request body (or the payload_json part of a multipart one).
func decode(t *testing.T, r recorded) map[string]any {
	t.Helper()
	body := r.Body
	if i := strings.Index(body, `name="payload_json"`); i >= 0 {
		body = body[i:]
		body = body[strings.Index(body, "{"):]
		body = body[:strings.LastIndex(body, "}")+1]
		if j := strings.Index(body, "\r\n--"); j >= 0 {
			body = body[:j]
		}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("decoding %s %s body %q: %v", r.Method, r.Path, r.Body, err)
	}
	return m
}

func content(t *testing.T, r recorded) string {
	t.Helper()
	m := decode(t, r)
	if d, ok := m["data"].(map[string]any); ok {
		m = d
	}
	s, _ := m["content"].(string)
	return s
}

func embedCount(t *testing.T, r recorded) int {
	t.Helper()
	m := decode(t, r)
	if d, ok := m["data"].(map[string]any); ok {
		m = d
	}
	e, _ := m["embeds"].([]any)
	return len(e)
}

func responseType(t *testing.T, r recorded) int {
	t.Helper()
	return int(decode(t, r)["type"].(float64))
}

func TestPing(t *testing.T) {
	h := newHarness(t)
	h.bot.onInteraction(h.bot.s, command("ping"))

	reqs := h.discord.all()
	if len(reqs) != 2 || reqs[0].Path != callbackPath {
		t.Fatalf("requests = %+v", reqs)
	}
	if responseType(t, reqs[0]) != int(discordgo.InteractionResponseChannelMessageWithSource) {
		t.Errorf("ping should reply immediately")
	}
	if !strings.HasPrefix(content(t, reqs[0]), "Pong") {
		t.Errorf("content = %q", content(t, reqs[0]))
	}
	if reqs[1].Method != http.MethodPatch || reqs[1].Path != originalPath || !strings.Contains(content(t, reqs[1]), "round trip") {
		t.Errorf("ping should edit in the round trip time, got %s %s %q", reqs[1].Method, reqs[1].Path, content(t, reqs[1]))
	}
}

func TestLink(t *testing.T) {
	for _, lc := range linkCases {
		t.Run(lc.command, func(t *testing.T) {
			h := newHarness(t)
			h.bot.onInteraction(h.bot.s, command(lc.command, usernameOpt(lc.option, "  alice ")))

			reqs := h.discord.all()
			if len(reqs) != 2 {
				t.Fatalf("requests = %+v", reqs)
			}
			if reqs[0].Path != callbackPath || responseType(t, reqs[0]) != int(discordgo.InteractionResponseDeferredChannelMessageWithSource) {
				t.Errorf("first request should defer the response: %+v", reqs[0])
			}
			if reqs[1].Method != http.MethodPatch || reqs[1].Path != originalPath {
				t.Errorf("second request should edit the response: %+v", reqs[1])
			}
			if got := content(t, reqs[1]); got != "(<@555>) :link: (Alice)" {
				t.Errorf("content = %q", got)
			}
			want := store.User{DiscordID: 555, Account: listenstest.Account(lc.service, "Alice")}
			if len(h.store.linked) != 1 || h.store.linked[0] != want {
				t.Errorf("stored = %+v, want %+v (the service's canonical name)", h.store.linked, want)
			}
		})
	}
}

func TestLinkFromDM(t *testing.T) {
	h := newHarness(t)
	ic := command("link-lastfm", usernameOpt("lastfm-username", "alice"))
	ic.Member = nil // DMs carry User instead of Member; the old code crashed here
	ic.User = &discordgo.User{ID: "777"}
	h.bot.onInteraction(h.bot.s, ic)
	if len(h.store.linked) != 1 || h.store.linked[0].DiscordID != 777 {
		t.Fatalf("stored = %+v", h.store.linked)
	}
}

func TestLinkFailures(t *testing.T) {
	for _, lc := range linkCases {
		tests := map[string]struct {
			lookupErr error
			storeErr  error
			want      string
		}{
			"unknown user":  {lookupErr: errors.Join(listens.ErrUserNotFound, errors.New("404")), want: "couldn't find a " + lc.label + " user called `alice`"},
			"service down":  {lookupErr: errors.New("timeout"), want: lc.label + " isn't responding"},
			"database down": {storeErr: errors.New("database down"), want: "unexpected error"},
		}
		for name, tc := range tests {
			t.Run(lc.command+"/"+name, func(t *testing.T) {
				h := newHarness(t)
				if tc.lookupErr != nil {
					*h.sources[lc.service] = fakeSource{err: tc.lookupErr}
				}
				h.store.err = tc.storeErr
				h.bot.onInteraction(h.bot.s, command(lc.command, usernameOpt(lc.option, "alice")))
				reqs := h.discord.all()
				if len(reqs) != 2 || !strings.Contains(content(t, reqs[1]), tc.want) {
					t.Fatalf("want reply containing %q, got %+v", tc.want, reqs)
				}
				if len(h.store.linked) != 0 {
					t.Fatalf("nothing should be stored, got %+v", h.store.linked)
				}
			})
		}
	}
}

func TestUnconfiguredServiceHasNoCommand(t *testing.T) {
	h := newHarnessWith(t, listens.ListenBrainz)
	h.bot.onInteraction(h.bot.s, command("link-lastfm", usernameOpt("lastfm-username", "alice")))
	if n := len(h.discord.all()); n != 0 || len(h.store.linked) != 0 {
		t.Fatalf("link-lastfm should be ignored without Last.fm, got %d requests, stored %+v", n, h.store.linked)
	}
}

func TestManualTriggerSplitsLargeDigests(t *testing.T) {
	h := newHarness(t)
	h.digest.fn = func(int) (*digest.Digest, error) { return digestWith(12), nil }
	h.bot.onInteraction(h.bot.s, command("manual-trigger"))

	reqs := h.discord.all()
	if len(reqs) != 3 {
		t.Fatalf("requests = %+v", reqs)
	}
	if responseType(t, reqs[0]) != int(discordgo.InteractionResponseDeferredChannelMessageWithSource) {
		t.Error("manual trigger must defer within Discord's 3 second window")
	}
	if reqs[1].Path != originalPath || embedCount(t, reqs[1]) != 10 {
		t.Errorf("first page should carry 10 embeds: %+v", reqs[1])
	}
	if reqs[2].Method != http.MethodPost || reqs[2].Path != followupPath || embedCount(t, reqs[2]) != 2 {
		t.Errorf("follow-up should carry the remaining 2 embeds: %+v", reqs[2])
	}
}

// A digest with a hole in it reads as complete, so stop at the first failure.
func TestManualTriggerStopsAtAFailedFollowUp(t *testing.T) {
	h := newHarness(t)
	h.digest.fn = func(int) (*digest.Digest, error) { return digestWith(25), nil }
	h.discord.respond = func(r recorded) (int, string) {
		if r.Method == http.MethodPost && r.Path == followupPath {
			return http.StatusForbidden, `{"message":"no"}`
		}
		return http.StatusOK, `{"id":"1"}`
	}
	h.bot.onInteraction(h.bot.s, command("manual-trigger"))
	followUps := 0
	for _, r := range h.discord.all() {
		if r.Path == followupPath {
			followUps++
		}
	}
	if followUps != 1 {
		t.Fatalf("sent %d follow-ups, want it to stop after the one that failed", followUps)
	}
}

func TestManualTriggerBuildFailure(t *testing.T) {
	h := newHarness(t)
	h.digest.fn = func(int) (*digest.Digest, error) { return nil, errors.New("database down") }
	h.bot.onInteraction(h.bot.s, command("manual-trigger"))
	reqs := h.discord.all()
	if len(reqs) != 2 || !strings.Contains(content(t, reqs[1]), "couldn't build the digest") {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestManualTriggerWhileBusy(t *testing.T) {
	h := newHarness(t)
	building, release := make(chan struct{}), make(chan struct{})
	h.digest.fn = func(int) (*digest.Digest, error) {
		close(building)
		<-release
		return digestWith(1), nil
	}
	first := make(chan struct{})
	go func() {
		h.bot.onInteraction(h.bot.s, command("manual-trigger"))
		close(first)
	}()
	<-building

	second := command("manual-trigger")
	second.ID = "int-2"
	h.bot.onInteraction(h.bot.s, second)
	close(release)
	<-first

	var busy *recorded
	for _, r := range h.discord.all() {
		if r.Path == "/interactions/int-2/itok/callback" {
			busy = &r
		}
	}
	if busy == nil || !strings.Contains(content(t, *busy), "already being generated") {
		t.Fatalf("second trigger should get a busy notice, requests = %+v", h.discord.all())
	}
	data := decode(t, *busy)["data"].(map[string]any)
	if int(data["flags"].(float64)) != int(discordgo.MessageFlagsEphemeral) {
		t.Error("busy notice should be ephemeral")
	}
	if h.digest.calls != 1 {
		t.Errorf("digest built %d times, want 1", h.digest.calls)
	}
}

func TestManualTriggerWorksAfterPanic(t *testing.T) {
	h := newHarness(t)
	h.digest.fn = func(call int) (*digest.Digest, error) {
		if call == 1 {
			panic("kaboom")
		}
		return digestWith(1), nil
	}
	h.bot.onInteraction(h.bot.s, command("manual-trigger")) // must not crash the test binary

	reqs := h.discord.all()
	if last := reqs[len(reqs)-1]; !strings.Contains(content(t, last), "Something went wrong") {
		t.Fatalf("expected an error reply, got %+v", reqs)
	}

	before := len(reqs)
	h.bot.onInteraction(h.bot.s, command("manual-trigger"))
	reqs = h.discord.all()[before:]
	if len(reqs) != 2 || reqs[1].Path != originalPath || embedCount(t, reqs[1]) != 1 {
		t.Fatalf("a later trigger should deliver the digest, got %+v", reqs)
	}
}

func TestIgnoresOtherInteractionTypes(t *testing.T) {
	h := newHarness(t)
	ic := command("ping")
	ic.Type = discordgo.InteractionMessageComponent
	ic.Data = discordgo.MessageComponentInteractionData{CustomID: "x"}
	h.bot.onInteraction(h.bot.s, ic) // ApplicationCommandData() would panic on this type
	ic = command("does-not-exist")
	h.bot.onInteraction(h.bot.s, ic)
	if n := len(h.discord.all()); n != 0 {
		t.Fatalf("expected no requests, got %d", n)
	}
}

func TestPostDigestRetriesServerErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		var calls int
		h.discord.respond = func(r recorded) (int, string) {
			calls++
			if calls <= 2 {
				return http.StatusInternalServerError, `{"message":"oops"}`
			}
			return http.StatusOK, `{"id":"1"}`
		}
		d := digestWith(1)
		d.Embeds = append(d.Embeds, &discordgo.MessageEmbed{Image: &discordgo.MessageEmbedImage{URL: "attachment://g.png"}})
		d.Files = []digest.File{{Name: "g.png", ContentType: "image/png", Data: []byte("PNGDATA")}}

		if err := h.bot.PostDigest(context.Background(), "chan-1", d); err != nil {
			t.Fatal(err)
		}
		reqs := h.discord.all()
		if len(reqs) != 3 {
			t.Fatalf("got %d requests, want 3", len(reqs))
		}
		for _, r := range reqs {
			if r.Path != "/channels/chan-1/messages" {
				t.Fatalf("unexpected path %s", r.Path)
			}
			// Every retry must carry the full attachment, not an exhausted reader.
			if !strings.Contains(r.Body, "PNGDATA") {
				t.Fatal("attachment missing from (re)tried request")
			}
		}
	})
}

// Discord refusing a message is final. Discord being unwell is not.
func TestPostDigestRetriesOnlyWhatCanSucceed(t *testing.T) {
	for status, attempts := range map[int]int{400: 1, 403: 1, 404: 1, 499: 1, 500: 5, 503: 5} {
		synctest.Test(t, func(t *testing.T) {
			h := newHarness(t)
			h.discord.respond = func(recorded) (int, string) { return status, `{"message":"no"}` }
			start := time.Now()
			if err := h.bot.PostDigest(t.Context(), "chan-1", digestWith(1)); err == nil {
				t.Fatal("expected an error")
			}
			if n := len(h.discord.all()); n != attempts {
				t.Errorf("status %d: got %d requests, want %d", status, n, attempts)
			}
			// 5s, 10s, 20s and 40s, each jittered by up to 20%.
			if took := time.Since(start); attempts > 1 && (took < 60*time.Second || took > 90*time.Second) {
				t.Errorf("status %d: gave up after %s, want about 75s", status, took)
			}
		})
	}
}

// Global commands and the version are settled once, on the first READY that
// gets through to Discord.
func TestReadySetsUpOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.bot.version = "v9"
		failing := true
		h.discord.respond = func(r recorded) (int, string) {
			if failing {
				return http.StatusInternalServerError, `{}`
			}
			if r.Method == http.MethodPut {
				return http.StatusOK, `[]`
			}
			return http.StatusOK, `{"description":"Hi"}`
		}
		ready := func() string {
			before := len(h.discord.all())
			h.bot.onReady(h.bot.s, &discordgo.Ready{User: &discordgo.User{ID: "app-1"}})
			synctest.Wait()
			var got []string
			for _, r := range h.discord.all()[before:] {
				got = append(got, r.Method+" "+r.Path)
			}
			slices.Sort(got)
			return strings.Join(got, ", ")
		}
		h.bot.s.MaxRestRetries = 0

		if got, want := ready(), "GET /applications/@me, PUT /applications/app-1/commands"; got != want {
			t.Errorf("first READY, Discord failing: %s, want %s", got, want)
		}
		failing = false
		if got, want := ready(), "GET /applications/@me, PATCH /applications/@me, PUT /applications/app-1/commands"; got != want {
			t.Errorf("second READY: %s, want %s", got, want)
		}
		if got := ready(); got != "" {
			t.Errorf("a later READY repeated the setup: %s", got)
		}
	})
}

func TestScheduledDigest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.digest.fn = func(call int) (*digest.Digest, error) {
			if call == 1 {
				return nil, errors.New("transient") // first attempt fails, retry succeeds
			}
			return digestWith(11), nil
		}
		h.bot.RunScheduledDigest(context.Background())

		reqs := h.discord.all()
		if len(reqs) != 2 || reqs[0].Path != "/channels/chan-1/messages" || embedCount(t, reqs[0]) != 10 || embedCount(t, reqs[1]) != 1 {
			t.Fatalf("requests = %+v", reqs)
		}
	})
}

// Stopping the bot mid-digest is not a failure members should hear about.
func TestScheduledDigestStaysQuietOnShutdown(t *testing.T) {
	h := newHarness(t)
	ctx, stop := context.WithCancel(t.Context())
	h.digest.fn = func(int) (*digest.Digest, error) {
		stop()
		return nil, context.Canceled
	}
	h.bot.RunScheduledDigest(ctx)
	if got := h.discord.all(); len(got) != 0 {
		t.Fatalf("the bot told the channel: %+v", got)
	}
}

func TestScheduledDigestTrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spans := tracetest.Record(t)
		h := newHarness(t)
		posts := 0
		h.discord.respond = func(recorded) (int, string) {
			if posts++; posts == 1 {
				return http.StatusForbidden, `{"message":"Missing Access"}`
			}
			return http.StatusOK, `{"id":"1"}`
		}
		h.bot.RunScheduledDigest(t.Context())
		h.bot.onInteraction(h.bot.s, command("ping"))

		got := spans()
		if len(got) != 3 ||
			!strings.HasPrefix(got[0], "weekly digest > discord post message message=1 !HTTP 403") ||
			!strings.HasPrefix(got[1], "weekly digest !message 1: HTTP 403") ||
			got[2] != "command ping" {
			t.Errorf("spans = %q", got)
		}
	})
}

func TestScheduledDigestReportsFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.digest.fn = func(int) (*digest.Digest, error) { return nil, errors.New("down") }
		start := time.Now()
		h.bot.RunScheduledDigest(context.Background())

		// 1m and 2m, each jittered by up to 20%.
		if took := time.Since(start); took < 144*time.Second || took > 216*time.Second {
			t.Errorf("gave up after %s, want about 3m", took)
		}
		if h.digest.calls != 3 {
			t.Errorf("expected 3 build attempts, got %d", h.digest.calls)
		}
		reqs := h.discord.all()
		if len(reqs) != 1 || !strings.Contains(content(t, reqs[0]), "couldn't build this week's digest") {
			t.Fatalf("requests = %+v", reqs)
		}
	})
}

func TestStartRejectsBadToken(t *testing.T) {
	h := newHarness(t)
	h.discord.respond = func(recorded) (int, string) { return http.StatusUnauthorized, `{"message":"401: Unauthorized"}` }
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.bot.Start(ctx); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("got %v, want ErrUnauthorized", err)
	}
	if n := len(h.discord.all()); n != 1 {
		t.Fatalf("a bad token should not be retried, got %d requests", n)
	}
}

func TestStartRetriesUntilCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.discord.respond = func(recorded) (int, string) { return http.StatusServiceUnavailable, `{}` }
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		err := h.bot.Start(ctx)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want the context error", err)
		}
		if n := len(h.discord.all()); n < 2 {
			t.Fatalf("expected repeated attempts during an outage, got %d", n)
		}
	})
}

func registeredCommands(t *testing.T, h *harness) []string {
	t.Helper()
	reqs := h.discord.all()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests, want 1", len(reqs))
	}
	if reqs[0].Method != http.MethodPut || reqs[0].Path != "/applications/app-1/guilds/guild-1/commands" {
		t.Fatalf("unexpected request %+v", reqs[0])
	}
	var cmds []struct{ Name string }
	if err := json.Unmarshal([]byte(reqs[0].Body), &cmds); err != nil {
		t.Fatalf("body = %s (%v)", reqs[0].Body, err)
	}
	var names []string
	for _, c := range cmds {
		names = append(names, c.Name)
	}
	return names
}

func TestRegisterCommandsOncePerGuild(t *testing.T) {
	h := newHarness(t)
	h.discord.respond = func(recorded) (int, string) { return http.StatusOK, `[]` }
	h.bot.s.State.User = &discordgo.User{ID: "app-1"}
	h.bot.registerCommands(h.bot.s, "guild-1", "Guild")
	h.bot.registerCommands(h.bot.s, "guild-1", "Guild") // e.g. after a reconnect

	if got := strings.Join(registeredCommands(t, h), ","); got != "ping,link-lastfm,link-listenbrainz,manual-trigger,channels" {
		t.Fatalf("registered commands = %s", got)
	}
}

func TestRegisterCommandsOnlyForConfiguredServices(t *testing.T) {
	h := newHarnessWith(t, listens.ListenBrainz)
	h.discord.respond = func(recorded) (int, string) { return http.StatusOK, `[]` }
	h.bot.s.State.User = &discordgo.User{ID: "app-1"}
	h.bot.registerCommands(h.bot.s, "guild-1", "Guild")

	if got := strings.Join(registeredCommands(t, h), ","); got != "ping,link-listenbrainz,manual-trigger,channels" {
		t.Fatalf("registered commands = %s", got)
	}
}

func TestHealth(t *testing.T) {
	h := newHarness(t)
	get := func() (int, Status) {
		rec := httptest.NewRecorder()
		h.bot.HealthHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		var st Status
		if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
			t.Fatalf("decoding %q: %v", rec.Body, err)
		}
		return rec.Code, st
	}

	if code, st := get(); code != http.StatusServiceUnavailable || st.Connected {
		t.Errorf("disconnected session: got %d %+v", code, st)
	}

	h.setGateway(true, time.Now())
	if code, st := get(); code != http.StatusOK || !st.Connected {
		t.Errorf("healthy session: got %d %+v", code, st)
	}

	h.setGateway(true, time.Now().Add(-10*time.Minute))
	if code, st := get(); code != http.StatusServiceUnavailable || !strings.Contains(st.Reason, "heartbeat") {
		t.Errorf("stale heartbeat: got %d %+v", code, st)
	}
}

func TestHealthDoesNotHangOnLockedSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.bot.s.Lock() // simulate discordgo stuck inside Open()
		defer h.bot.s.Unlock()
		start := time.Now()
		st := h.bot.Healthy()
		if st.Connected || !strings.Contains(st.Reason, "locked") {
			t.Fatalf("got %+v", st)
		}
		if took := time.Since(start); took != 10*time.Second {
			t.Fatalf("health check took %s, want 10s", took)
		}
	})
}

func TestHealthWaitsForABusySession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.setGateway(true, time.Now())
		h.bot.s.Lock() // a normal connect takes a moment
		time.AfterFunc(3*time.Second, h.bot.s.Unlock)
		if st := h.bot.Healthy(); !st.Connected {
			t.Fatalf("got %+v", st)
		}
	})
}
