package fakeworld_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/fakeworld"
	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"
)

const (
	token   = "test-token"
	channel = "700000000000000001"
	lastfm  = "test-key"
	app     = "800000000000000001"
	guild   = "800000000000000002"
)

// harness is a world and a client that reaches it the way the bot does: only
// through the proxy, trusting only the saved CA certificate.
type harness struct {
	t      *testing.T
	driver *fakeworld.Client
	proxy  *url.URL
	tls    *tls.Config
	http   *http.Client
}

func start(t *testing.T) *harness {
	t.Helper()
	made, err := fakeworld.NewAuthority()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := made.Save(dir); err != nil {
		t.Fatal(err)
	}
	ca, err := fakeworld.LoadAuthority(dir)
	if err != nil {
		t.Fatal(err)
	}
	pem, err := os.ReadFile(filepath.Join(dir, fakeworld.AuthorityCert))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(pem)

	listen := func() net.Listener {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return ln
	}
	proxy, control := listen(), listen()
	w := fakeworld.New(fakeworld.Config{Authority: ca, Token: token, ChannelID: channel, LastFMKey: lastfm})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Serve(ctx, proxy, control) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})

	h := &harness{t: t, driver: fakeworld.NewClient(control.Addr().String()), tls: &tls.Config{RootCAs: roots},
		proxy: &url.URL{Scheme: "http", Host: proxy.Addr().String()}}
	tr := &http.Transport{Proxy: http.ProxyURL(h.proxy), TLSClientConfig: h.tls}
	t.Cleanup(tr.CloseIdleConnections)
	h.http = &http.Client{Transport: tr, Timeout: 5 * time.Second}
	return h
}

func (h *harness) state() fakeworld.Snapshot {
	h.t.Helper()
	s, err := h.driver.State(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

// call sends body as JSON, or as given when it is a *bytes.Buffer with its own
// content type.
func (h *harness) call(method, path string, body any, auth string) (int, string) {
	h.t.Helper()
	contentType := "application/json"
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case form:
		contentType, r = b.contentType, b.body
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			h.t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, "https://discord.com/api/v9"+path, r)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", auth)
	resp, err := h.http.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

type form struct {
	contentType string
	body        *bytes.Buffer
}

func multipartForm(t *testing.T, payload, filename string) form {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	_ = mw.WriteField("payload_json", payload)
	fw, err := mw.CreateFormFile("files[0]", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("PNG"))
	_ = mw.Close()
	return form{mw.FormDataContentType(), &b}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// connect opens a real discordgo session, configured like the bot's.
func (h *harness) connect() *discordgo.Session {
	h.t.Helper()
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		h.t.Fatal(err)
	}
	s.Identify.Intents = discordgo.IntentsGuilds
	s.Client = h.http
	s.Dialer = &websocket.Dialer{Proxy: http.ProxyURL(h.proxy), TLSClientConfig: h.tls}
	s.LogLevel = -1
	if err := s.Open(); err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { s.Close() })
	waitFor(h.t, "the bot to be online", func() bool { return h.state().BotOnline })
	return s
}

var ping = map[string]any{"name": "ping", "description": "Ping"}

func (h *harness) register(cmds ...any) {
	h.t.Helper()
	if status, body := h.call("PUT", "/applications/"+app+"/guilds/"+guild+"/commands", cmds, "Bot "+token); status != 200 {
		h.t.Fatalf("registering commands: %d %s", status, body)
	}
}

// Every refusal must be the 4xx Discord sends, and must be recorded.
func TestDiscordRefusesWhatDiscordRefuses(t *testing.T) {
	t.Parallel()
	post := "/channels/" + channel + "/messages"
	commands := "/applications/" + app + "/guilds/" + guild + "/commands"
	embeds := func(n int, e map[string]any) map[string]any {
		var list []any
		for range n {
			list = append(list, e)
		}
		return map[string]any{"embeds": list}
	}
	option := func(name string, required bool) map[string]any {
		return map[string]any{"type": 3, "name": name, "description": "d", "required": required}
	}
	withOptions := func(opts ...any) []any {
		return []any{map[string]any{"name": "ping", "description": "Ping", "options": opts}}
	}
	typed := func(kind int, name string, nested ...any) map[string]any {
		return map[string]any{"type": kind, "name": name, "description": "d", "options": nested}
	}
	tests := []struct {
		name, method, path string
		body               any
		status             int
		says               string
	}{
		{"11 embeds", "POST", post, embeds(11, map[string]any{"title": "a"}), 400, "10 or fewer"},
		{"6001 embed characters", "POST", post, embeds(3, map[string]any{"description": strings.Repeat("é", 2001)}), 400, "maximum size of 6000"},
		{"long title", "POST", post, embeds(1, map[string]any{"title": strings.Repeat("a", 257)}), 400, "embeds[0].title"},
		{"long description", "POST", post, embeds(1, map[string]any{"description": strings.Repeat("a", 4097)}), 400, "embeds[0].description"},
		{"empty embed", "POST", post, embeds(1, map[string]any{}), 400, "required"},
		{"missing attachment", "POST", post, embeds(1, map[string]any{"image": map[string]any{"url": "attachment://plays.png"}}), 400, "plays.png"},
		{"wrong attachment", "POST", post, multipartForm(t, `{"embeds":[{"image":{"url":"attachment://plays.png"}}]}`, "other.png"), 400, "plays.png"},
		{"empty message", "POST", post, map[string]any{"content": " "}, 400, "50006"},
		{"long content", "POST", post, map[string]any{"content": strings.Repeat("a", 2001)}, 400, "2000 or fewer"},
		{"unknown channel", "POST", "/channels/1/messages", map[string]any{"content": "hi"}, 404, "10003"},
		{"channel the bot may only read", "POST", "/channels/710000000000000003/messages", map[string]any{"content": "hi"}, 403, "50013"},
		{"unknown route", "GET", "/guilds/1/bans", nil, 404, "Not Found"},
		{"uppercase command", "PUT", commands, []any{map[string]any{"name": "Ping", "description": "d"}}, 400, "name"},
		{"command without description", "PUT", commands, []any{map[string]any{"name": "ping"}}, 400, "description"},
		{"duplicate command", "PUT", commands, []any{ping, ping}, 400, "unique"},
		{"option with a space", "PUT", commands, withOptions(option("a b", true)), 400, "options[0].name"},
		{"required option last", "PUT", commands, withOptions(option("a", false), option("b", true)), 400, "Required options"},
		{"subcommand beside an option", "PUT", commands, withOptions(typed(1, "a"), option("b", false)), 400, "mutually exclusive"},
		{"subcommand in a subcommand", "PUT", commands, withOptions(typed(1, "a", typed(1, "b"))), 400, "not allowed at this level"},
		{"options in a text option", "PUT", commands, withOptions(typed(3, "a", option("b", false))), 400, "have options"},
		{"channel types on text", "PUT", commands, withOptions(map[string]any{"type": 3, "name": "a", "description": "d", "channel_types": []int{0}}), 400, "channel_types"},
		{"long choice", "PUT", commands, withOptions(map[string]any{"type": 3, "name": "a", "description": "d", "choices": []any{map[string]any{"name": strings.Repeat("a", 101), "value": "v"}}}), 400, "choices[0].name"},
		{"bad permissions", "PUT", commands, []any{map[string]any{"name": "ping", "description": "Ping", "default_member_permissions": "admin"}}, 400, "default_member_permissions"},
		{"unknown server", "PUT", "/applications/" + app + "/guilds/1/commands", []any{ping}, 403, "50001"},
		{"long About Me", "PATCH", "/applications/@me", map[string]any{"description": strings.Repeat("a", 401)}, 400, "400 or fewer"},
		{"edit before acknowledgement", "PATCH", "/webhooks/" + app + "/nope/messages/@original", map[string]any{"content": "hi"}, 404, "10015"},
		{"unknown interaction", "POST", "/interactions/1/nope/callback", map[string]any{"type": 5}, 404, "10062"},
	}
	h := start(t)
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := h.call(tt.method, tt.path, tt.body, "Bot "+token)
			if status != tt.status || !strings.Contains(body, tt.says) {
				t.Errorf("got %d %s; want %d mentioning %q", status, body, tt.status, tt.says)
			}
			if got := len(h.state().Violations); got != i+1 {
				t.Errorf("%d violations recorded, want %d", got, i+1)
			}
		})
	}
	if status, _ := h.call("GET", "/users/@me", nil, "Bot wrong"); status != 401 {
		t.Errorf("wrong token: got %d, want 401", status)
	}
	if msgs, err := h.driver.Messages(context.Background()); err != nil || len(msgs) != 0 {
		t.Errorf("a refused message was stored: %v %v", msgs, err)
	}
}

func TestDiscordAcceptsMessagesAtTheLimits(t *testing.T) {
	t.Parallel()
	h := start(t)
	var list []any
	for range 10 {
		list = append(list, map[string]any{"title": strings.Repeat("t", 256), "description": strings.Repeat("é", 344)})
	}
	if status, body := h.call("POST", "/channels/"+channel+"/messages", map[string]any{"embeds": list}, "Bot "+token); status != 200 {
		t.Errorf("a message of 10 embeds and 6000 characters: %d %s", status, body)
	}
	f := multipartForm(t, `{"embeds":[{"image":{"url":"attachment://plays.png"}}]}`, "plays.png")
	if status, body := h.call("POST", "/channels/"+channel+"/messages", f, "Bot "+token); status != 200 {
		t.Errorf("a message with an attachment: %d %s", status, body)
	}
	msgs, err := h.driver.Messages(context.Background())
	if err != nil || len(msgs) != 2 || len(msgs[1].Attachments) != 1 {
		t.Fatalf("messages = %+v, %v", msgs, err)
	}
	if data, err := h.driver.Attachment(context.Background(), msgs[1].Attachments[0].ID); err != nil || string(data) != "PNG" {
		t.Errorf("attachment = %q, %v", data, err)
	}
	if v := h.state().Violations; len(v) != 0 {
		t.Errorf("violations: %+v", v)
	}
}

func TestSlashCommandWithDiscordgo(t *testing.T) {
	t.Parallel()
	h := start(t)
	s := h.connect()
	opt := map[string]any{"type": 3, "name": "name", "description": "d", "required": true, "max_length": 5}
	h.register(map[string]any{"name": "greet", "description": "Greet", "options": []any{opt}})
	s.AddHandler(func(s *discordgo.Session, i *discordgo.InteractionCreate) {
		_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseDeferredChannelMessageWithSource})
		text := "Hello " + i.ApplicationCommandData().Options[0].StringValue() + ", " + i.Member.User.ID
		_, _ = s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &text})
		_, _ = s.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{Content: "Bye"})
	})

	ctx := context.Background()
	for _, bad := range []map[string]string{nil, {"name": "toolong"}, {"name": "a", "other": "b"}} {
		if _, err := h.driver.Slash(ctx, "42", "greet", bad); err == nil {
			t.Errorf("the Discord app would not send options %v", bad)
		}
	}
	if _, err := h.driver.Slash(ctx, "42", "nope", nil); err == nil || !strings.Contains(err.Error(), "/greet") {
		t.Errorf("unknown command: %v", err)
	}
	id, err := h.driver.Slash(ctx, "42", "greet", map[string]string{"name": "Ann"})
	if err != nil {
		t.Fatal(err)
	}
	var it fakeworld.Interaction
	waitFor(t, "the reply", func() bool {
		it, err = h.driver.Interaction(ctx, id)
		return err == nil && len(it.Messages) == 2
	})
	if m := it.Messages[0]; m.Content != "Hello Ann, 42" || m.Thinking {
		t.Errorf("reply = %+v", m)
	}
	if v := h.state().Violations; len(v) != 0 {
		t.Errorf("violations: %+v", v)
	}
}

func TestSubcommandsChannelsAndPermissions(t *testing.T) {
	t.Parallel()
	h := start(t)
	s := h.connect()
	h.register(map[string]any{"name": "move", "description": "Move", "default_member_permissions": "32", "options": []any{
		map[string]any{"type": 1, "name": "show", "description": "Show"},
		map[string]any{"type": 1, "name": "set", "description": "Set", "options": []any{
			map[string]any{"type": 3, "name": "what", "description": "d", "required": true, "choices": []any{map[string]any{"name": "The digest", "value": "digest"}}},
			map[string]any{"type": 7, "name": "to", "description": "d", "required": true, "channel_types": []int{0, 5}},
		}},
	}})
	got := make(chan *discordgo.InteractionCreate, 1)
	s.AddHandler(func(s *discordgo.Session, i *discordgo.InteractionCreate) {
		_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseDeferredChannelMessageWithSource})
		got <- i
	})

	ctx := context.Background()
	good := map[string]string{"what": "The digest", "to": "#stats"}
	for _, bad := range []struct {
		user, command string
		options       map[string]string
		says          string
	}{
		{"42", "move show", nil, "does not offer /move"},
		{fakeworld.ManagerID, "move", nil, "show, set"},
		{fakeworld.ManagerID, "move away", nil, "no subcommand away"},
		{fakeworld.ManagerID, "move set", map[string]string{"what": "digest", "to": "stats"}, `"The digest"`},
		{fakeworld.ManagerID, "move set", map[string]string{"what": "The digest", "to": "nowhere"}, "#stats"},
	} {
		if _, err := h.driver.Slash(ctx, bad.user, bad.command, bad.options); err == nil || !strings.Contains(err.Error(), bad.says) {
			t.Errorf("/%s %v by %s: %v; want an error with %q", bad.command, bad.options, bad.user, err, bad.says)
		}
	}
	if _, err := h.driver.Slash(ctx, fakeworld.ManagerID, "move set", good); err != nil {
		t.Fatal(err)
	}
	i := <-got
	sub := i.ApplicationCommandData().Options[0]
	target := sub.GetOption("to").ChannelValue(nil).ID
	if sub.Name != "set" || sub.GetOption("what").StringValue() != "digest" || i.ApplicationCommandData().Resolved.Channels[target].Name != "stats" {
		t.Errorf("the bot received %+v", i.ApplicationCommandData())
	}
	if i.Member.Permissions&discordgo.PermissionManageGuild == 0 {
		t.Errorf("the manager's permissions are %d", i.Member.Permissions)
	}

	perms := func(channelID string) int64 {
		p, err := s.State.UserChannelPermissions(app, channelID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := perms(target); p&discordgo.PermissionSendMessages == 0 {
		t.Errorf("the bot has %d in #stats, and should be able to post", p)
	}
	if p := perms("710000000000000003"); p&discordgo.PermissionSendMessages != 0 || p&discordgo.PermissionViewChannel == 0 {
		t.Errorf("the bot has %d in #read-only, and should only be able to read", p)
	}

	// The bot hears about a deleted channel. Posting there fails, but the bot
	// may have been offline when it happened, so it is not a violation.
	if err := h.driver.DeleteChannel(ctx, "stats"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the bot to hear about the deletion", func() bool { _, err := s.State.Channel(target); return err != nil })
	if status, body := h.call("POST", "/channels/"+target+"/messages", map[string]any{"content": "hi"}, "Bot "+token); status != 404 {
		t.Errorf("posting to a deleted channel: %d %s", status, body)
	}
	if err := h.driver.DeleteChannel(ctx, "stats"); err == nil {
		t.Error("deleted the same channel twice")
	}
	if v := h.state().Violations; len(v) != 0 {
		t.Errorf("violations: %+v", v)
	}
}

func TestInteractionRules(t *testing.T) {
	t.Parallel()
	h := start(t)
	s := h.connect()
	h.register(ping)
	got := make(chan *discordgo.InteractionCreate, 2)
	s.AddHandler(func(_ *discordgo.Session, i *discordgo.InteractionCreate) { got <- i })
	send := func() (string, *discordgo.InteractionCreate) {
		id, err := h.driver.Slash(context.Background(), "42", "ping", nil)
		if err != nil {
			t.Fatal(err)
		}
		return id, <-got
	}
	ignoredID, _ := send()

	_, i := send()
	callback := "/interactions/" + i.ID + "/" + i.Token + "/callback"
	edit := "/webhooks/" + app + "/" + i.Token + "/messages/@original"
	steps := []struct {
		what, method, path string
		body               any
		status             int
	}{
		{"edit before the acknowledgement", "PATCH", edit, map[string]any{"content": "x"}, 404},
		{"acknowledge", "POST", callback, map[string]any{"type": 5}, 204},
		{"acknowledge again", "POST", callback, map[string]any{"type": 5}, 400},
		{"edit to nothing", "PATCH", edit, map[string]any{}, 400},
		{"edit", "PATCH", edit, map[string]any{"content": "x"}, 200},
	}
	for _, st := range steps {
		if status, body := h.call(st.method, st.path, st.body, ""); status != st.status {
			t.Errorf("%s: got %d %s, want %d", st.what, status, body, st.status)
		}
	}
	waitFor(t, "the ignored command to expire", func() bool {
		it, err := h.driver.Interaction(context.Background(), ignoredID)
		return err == nil && it.Expired
	})
	if v := h.state().Violations; len(v) != 4 || !strings.Contains(v[3].Detail, "did not respond") {
		t.Errorf("violations = %+v, want 3 refusals and the expiry", v)
	}
}

func TestGatewayFaultThenResume(t *testing.T) {
	t.Parallel()
	h := start(t)
	s := h.connect()
	h.register(ping)
	ctx := context.Background()
	if err := h.driver.SetFault(ctx, fakeworld.FaultGateway, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the bot to drop", func() bool { return !h.state().BotOnline })
	if _, err := h.driver.Slash(ctx, "42", "ping", nil); err == nil {
		t.Error("a member used a command while the bot was offline")
	}
	if err := h.driver.SetFault(ctx, fakeworld.FaultGateway, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the bot to resume", func() bool { return h.state().BotOnline })
	if st := h.state(); st.Resumes != 1 || st.Identifies != 1 {
		t.Errorf("identifies = %d, resumes = %d; want 1 and 1", st.Identifies, st.Resumes)
	}

	// A clean close ends the session, so discordgo's resume is refused and it
	// must identify again.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the bot to leave", func() bool { return !h.state().BotOnline })
	if err := s.Open(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the bot to identify again", func() bool { return h.state().Identifies == 2 })
	if v := h.state().Violations; len(v) != 0 {
		t.Errorf("violations: %+v", v)
	}
}

func TestLostReplyStoresOneMessage(t *testing.T) {
	t.Parallel()
	h := start(t)
	ctx := context.Background()
	if err := h.driver.SetFault(ctx, fakeworld.FaultLostReply, true); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("POST", "https://discord.com/api/v9/channels/"+channel+"/messages", strings.NewReader(`{"content":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bot "+token)
	if resp, err := h.http.Do(req); err == nil {
		resp.Body.Close()
		t.Fatalf("got an answer: %s", resp.Status)
	}
	if status, body := h.call("POST", "/channels/"+channel+"/messages", map[string]any{"content": "hi"}, "Bot "+token); status != 200 {
		t.Errorf("the fault did not clear: %d %s", status, body)
	}
	msgs, err := h.driver.Messages(ctx)
	if err != nil || len(msgs) != 2 || !msgs[0].ReplyLost || msgs[1].ReplyLost {
		t.Errorf("messages = %+v, %v", msgs, err)
	}
}

func TestProxyRefusesOtherHosts(t *testing.T) {
	t.Parallel()
	h := start(t)
	for _, u := range []string{"https://example.com/", "https://discord.com:8443/", "http://discord.com/"} {
		resp, err := h.http.Get(u)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode < 400 {
				t.Errorf("%s answered %s", u, resp.Status)
			}
		}
	}
	if v := h.state().Violations; len(v) != 3 || !strings.Contains(v[0].Detail, "example.com") {
		t.Errorf("violations = %+v", v)
	}
}

func TestListeningServices(t *testing.T) {
	t.Parallel()
	h := start(t)
	now := time.Now()
	week := now.Add(-7 * 24 * time.Hour)
	lb := "https://api.listenbrainz.org/1/user/"
	fm := "https://ws.audioscrobbler.com/2.0/?api_key=" + lastfm
	window := fmt.Sprintf("&from=%d&to=%d", week.Unix(), now.Unix())
	tests := []struct {
		name, url string
		status    int
		want      string // a substring of the body
		plays     int
	}{
		{"listenbrainz busy", fmt.Sprintf("%sbusy_bea/listens?min_ts=%d&max_ts=%d&count=1000", lb, week.Unix(), now.Unix()+1), 200, "*NSYNC", 9},
		{"listenbrainz one page", lb + "busy_bea/listens?count=2", 200, "*NSYNC", 2},
		{"listenbrainz quiet", fmt.Sprintf("%squiet_quinn/listens?min_ts=%d", lb, week.Unix()), 200, `"listens":[]`, 0},
		{"listenbrainz failing", lb + "failing_fay/listens", 503, "offline", 0},
		{"listenbrainz failing can be linked", lb + "failing_fay/listen-count", 200, "count", 0},
		{"listenbrainz unknown", lb + "nobody/listen-count", 404, "Cannot find user", 0},
		{"last.fm canonical name", fm + "&method=user.getInfo&user=busybob", 200, `"BusyBob"`, 0},
		{"last.fm busy", fm + "&method=user.getRecentTracks&user=BusyBob&limit=200" + window, 200, "nowplaying", 9},
		{"last.fm last page", fm + "&method=user.getRecentTracks&user=BusyBob&limit=8&page=2" + window, 200, `"totalPages":"2"`, 1},
		{"last.fm quiet", fm + "&method=user.getRecentTracks&user=QuietKim" + window, 200, `"track":[]`, 0},
		{"last.fm failing", fm + "&method=user.getRecentTracks&user=FailingFred", 503, "Operation failed", 0},
		{"last.fm unknown", fm + "&method=user.getInfo&user=nobody", 404, "User not found", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := h.http.Get(tt.url)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			plays := strings.Count(string(raw), `"listened_at"`) + strings.Count(string(raw), `"uts"`)
			if resp.StatusCode != tt.status || !strings.Contains(string(raw), tt.want) || plays != tt.plays {
				t.Errorf("got %d with %d plays: %s\nwant %d with %d plays and %q", resp.StatusCode, plays, raw, tt.status, tt.plays, tt.want)
			}
		})
	}
	if v := h.state().Violations; len(v) != 0 {
		t.Errorf("violations: %+v", v)
	}
}
