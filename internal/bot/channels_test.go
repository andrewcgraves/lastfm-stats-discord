package bot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/digest"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
	"github.com/bwmarrin/discordgo"
)

const canPost = discordgo.PermissionViewChannel | discordgo.PermissionSendMessages |
	discordgo.PermissionEmbedLinks | discordgo.PermissionAttachFiles

// newGuildHarness runs a bot that has joined guild-1, which holds the default
// channel chan-1 and another channel, chan-2. Everyone there has perms.
func newGuildHarness(t *testing.T, perms int64) *harness {
	t.Helper()
	h := newHarness(t)
	h.bot.s.State.User = &discordgo.User{ID: "bot-1"}
	err := h.bot.s.State.GuildAdd(&discordgo.Guild{
		ID:    "guild-1",
		Roles: []*discordgo.Role{{ID: "guild-1", Permissions: perms}},
		Channels: []*discordgo.Channel{
			{ID: "chan-1", GuildID: "guild-1"},
			{ID: "chan-2", GuildID: "guild-1"},
		},
		Members: []*discordgo.Member{{GuildID: "guild-1", User: &discordgo.User{ID: "bot-1"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func showCommand() *discordgo.InteractionCreate {
	return command("channels", &discordgo.ApplicationCommandInteractionDataOption{
		Name: "show", Type: discordgo.ApplicationCommandOptionSubCommand,
	})
}

func setCommand(channelID string) *discordgo.InteractionCreate {
	return command("channels", &discordgo.ApplicationCommandInteractionDataOption{
		Name: "set", Type: discordgo.ApplicationCommandOptionSubCommand,
		Options: []*discordgo.ApplicationCommandInteractionDataOption{
			{Name: "messages", Type: discordgo.ApplicationCommandOptionString, Value: "listening-digest"},
			{Name: "channel", Type: discordgo.ApplicationCommandOptionChannel, Value: channelID},
		},
	})
}

// reply runs ic and returns the text the user ends up seeing, checking that
// only they can see it.
func reply(t *testing.T, h *harness, ic *discordgo.InteractionCreate) string {
	t.Helper()
	h.bot.onInteraction(h.bot.s, ic)
	reqs := h.discord.all()
	if len(reqs) < 2 {
		t.Fatalf("requests = %+v", reqs)
	}
	first, last := reqs[0], reqs[len(reqs)-1]
	if first.Path != callbackPath || responseType(t, first) != int(discordgo.InteractionResponseDeferredChannelMessageWithSource) {
		t.Errorf("first request should defer the response: %+v", first)
	}
	if flags, _ := decode(t, first)["data"].(map[string]any)["flags"].(float64); int(flags) != int(discordgo.MessageFlagsEphemeral) {
		t.Errorf("the reply should be ephemeral: %+v", first)
	}
	if last.Method != http.MethodPatch || last.Path != originalPath {
		t.Errorf("last request should edit the response: %+v", last)
	}
	return content(t, last)
}

func TestSetChannel(t *testing.T) {
	for name, perms := range map[string]int64{
		"exactly the needed permissions": canPost,
		"administrator":                  discordgo.PermissionAdministrator,
	} {
		t.Run(name, func(t *testing.T) {
			h := newGuildHarness(t, perms)
			if got := reply(t, h, setCommand("chan-2")); got != "Weekly listening digest: now posted in <#chan-2>." {
				t.Errorf("reply = %q", got)
			}
			if got := h.store.channels[store.ListeningDigest]; got != "chan-2" {
				t.Errorf("saved channel = %q, want chan-2", got)
			}
		})
	}
}

// What the gateway state doesn't hold has to come from REST.
func TestSetChannelWithoutState(t *testing.T) {
	h := newHarness(t)
	h.bot.s.State.User = &discordgo.User{ID: "bot-1"}
	h.discord.respond = func(r recorded) (int, string) {
		switch r.Path {
		case "/channels/chan-1", "/channels/chan-2":
			return http.StatusOK, `{"id":"` + strings.TrimPrefix(r.Path, "/channels/") + `","guild_id":"guild-1"}`
		case "/guilds/guild-1":
			// 52224 is View Channel, Send Messages, Embed Links and Attach Files.
			return http.StatusOK, `{"id":"guild-1","roles":[{"id":"guild-1","permissions":"52224"}]}`
		case "/guilds/guild-1/members/bot-1":
			return http.StatusOK, `{"user":{"id":"bot-1"},"roles":[]}`
		}
		return http.StatusOK, `{"id":"1"}`
	}
	if got := reply(t, h, setCommand("chan-2")); !strings.Contains(got, "now posted in <#chan-2>") {
		t.Errorf("reply = %q", got)
	}
	if got := h.store.channels[store.ListeningDigest]; got != "chan-2" {
		t.Errorf("saved channel = %q, want chan-2", got)
	}
}

func TestChannelsOnlyInHomeServer(t *testing.T) {
	for where, guildID := range map[string]string{"another server": "guild-2", "a DM": ""} {
		for name, newCommand := range map[string]func() *discordgo.InteractionCreate{
			"show": showCommand,
			"set":  func() *discordgo.InteractionCreate { return setCommand("chan-2") },
		} {
			t.Run(name+" from "+where, func(t *testing.T) {
				h := newGuildHarness(t, canPost)
				ic := newCommand()
				ic.GuildID = guildID
				if got := reply(t, h, ic); got != "`/channels` only works in the server I post to." {
					t.Errorf("reply = %q", got)
				}
				if len(h.store.channels) != 0 {
					t.Errorf("nothing should be saved, got %v", h.store.channels)
				}
			})
		}
	}
}

// A default channel outside any server has an empty server ID, like a DM does.
// The two must not count as the same server.
func TestChannelsInDMWithoutHomeServer(t *testing.T) {
	h := newHarness(t)
	h.bot.s.State.User = &discordgo.User{ID: "bot-1"}
	ic := showCommand()
	ic.GuildID = ""
	if got := reply(t, h, ic); got != "`/channels` only works in the server I post to." {
		t.Errorf("reply = %q", got)
	}
}

func TestSetChannelNamesMissingPermissions(t *testing.T) {
	for want, perms := range map[string]int64{
		"View Channel":              canPost &^ discordgo.PermissionViewChannel,
		"Send Messages":             canPost &^ discordgo.PermissionSendMessages,
		"Embed Links, Attach Files": discordgo.PermissionViewChannel | discordgo.PermissionSendMessages,
	} {
		t.Run(want, func(t *testing.T) {
			h := newGuildHarness(t, perms)
			if got := reply(t, h, setCommand("chan-2")); !strings.HasSuffix(got, "I'm missing these permissions there: "+want+".") {
				t.Errorf("reply = %q", got)
			}
			if len(h.store.channels) != 0 {
				t.Errorf("nothing should be saved, got %v", h.store.channels)
			}
		})
	}
}

func TestSetChannelFailures(t *testing.T) {
	tests := map[string]struct {
		channel string
		setup   func(h *harness)
		want    string
	}{
		"permission lookup fails": {
			channel: "chan-unknown", // not in the state, so discordgo asks Discord
			setup: func(h *harness) {
				h.discord.respond = func(r recorded) (int, string) {
					if r.Path == "/channels/chan-unknown" {
						return http.StatusForbidden, `{"message":"Missing Access","code":50001}`
					}
					return http.StatusOK, `{"id":"1"}`
				}
			},
			want: "couldn't check <#chan-unknown>",
		},
		"home server lookup fails": {
			channel: "chan-2",
			setup: func(h *harness) {
				if err := h.bot.s.State.ChannelRemove(&discordgo.Channel{ID: "chan-1", GuildID: "guild-1"}); err != nil {
					panic(err)
				}
				h.discord.respond = func(r recorded) (int, string) {
					if r.Path == "/channels/chan-1" {
						return http.StatusInternalServerError, `{"message":"oops"}`
					}
					return http.StatusOK, `{"id":"1"}`
				}
			},
			want: "couldn't check which server I post to",
		},
		"database down": {
			channel: "chan-2",
			setup:   func(h *harness) { h.store.err = errors.New("database down") },
			want:    "unexpected error saving the channel",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			h := newGuildHarness(t, canPost)
			tc.setup(h)
			if got := reply(t, h, setCommand(tc.channel)); !strings.Contains(got, tc.want) {
				t.Errorf("reply = %q, want it to contain %q", got, tc.want)
			}
			if len(h.store.channels) != 0 {
				t.Errorf("nothing should be saved, got %v", h.store.channels)
			}
		})
	}
}

func TestShowChannels(t *testing.T) {
	h := newGuildHarness(t, canPost)
	if got := reply(t, h, showCommand()); got != "Weekly listening digest: <#chan-1> (default)" {
		t.Errorf("before any choice: reply = %q", got)
	}
	h.store.channels = map[store.Feed]string{store.ListeningDigest: "chan-2"}
	if got := reply(t, h, showCommand()); got != "Weekly listening digest: <#chan-2>" {
		t.Errorf("after a choice: reply = %q", got)
	}
	h.store.err = errors.New("database down")
	if got := reply(t, h, showCommand()); !strings.Contains(got, "unexpected error reading the channels") {
		t.Errorf("database down: reply = %q", got)
	}
}

func TestScheduledDigestChannel(t *testing.T) {
	built := func(int) (*digest.Digest, error) { return digestWith(1), nil }
	broken := func(int) (*digest.Digest, error) { return nil, errors.New("down") }
	tests := map[string]struct {
		build     func(int) (*digest.Digest, error)
		failReads int
		want      string
	}{
		"digest":                              {build: built, want: "chan-2"},
		"failure notice":                      {build: broken, want: "chan-2"},
		"digest after one failed read":        {build: built, failReads: 1, want: "chan-2"},
		"digest while the database is down":   {build: built, failReads: 100, want: "chan-1"},
		"failure notice, database still down": {build: broken, failReads: 100, want: "chan-1"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.digest.fn = tc.build
			h.store.channels = map[store.Feed]string{store.ListeningDigest: "chan-2"}
			h.store.failReads = tc.failReads
			h.bot.RunScheduledDigest(context.Background())

			reqs := h.discord.all()
			if len(reqs) != 1 || reqs[0].Path != "/channels/"+tc.want+"/messages" {
				t.Fatalf("want one message in %s, got %+v", tc.want, reqs)
			}
		})
	}
}

// A channel that worked when it was chosen can be deleted later.
func TestScheduledDigestWhenTheChannelIsGone(t *testing.T) {
	h := newHarness(t)
	h.store.channels = map[store.Feed]string{store.ListeningDigest: "chan-2"}
	h.discord.respond = func(r recorded) (int, string) {
		if r.Path == "/channels/chan-2/messages" {
			return http.StatusNotFound, `{"message":"Unknown Channel","code":10003}`
		}
		return http.StatusOK, `{"id":"1"}`
	}
	h.bot.RunScheduledDigest(context.Background())

	reqs := h.discord.all()
	if len(reqs) != 3 {
		t.Fatalf("want one refused post, a notice and the digest, got %+v", reqs)
	}
	if reqs[1].Path != "/channels/chan-1/messages" || !strings.Contains(content(t, reqs[1]), "can't post in <#chan-2>") {
		t.Errorf("the default channel should be told why, got %+v", reqs[1])
	}
	if reqs[2].Path != "/channels/chan-1/messages" || embedCount(t, reqs[2]) != 1 {
		t.Errorf("the digest should go to the default channel, got %+v", reqs[2])
	}
}

func TestScheduledDigestWhenTheDefaultChannelIsGone(t *testing.T) {
	h := newHarness(t)
	h.discord.respond = func(recorded) (int, string) {
		return http.StatusNotFound, `{"message":"Unknown Channel","code":10003}`
	}
	h.bot.RunScheduledDigest(context.Background())
	if n := len(h.discord.all()); n != 1 {
		t.Fatalf("there is nowhere else to post, got %d requests", n)
	}
}

func TestChannelsRegistration(t *testing.T) {
	h := newHarness(t)
	h.discord.respond = func(recorded) (int, string) { return http.StatusOK, `[]` }
	h.bot.s.State.User = &discordgo.User{ID: "app-1"}
	h.bot.registerCommands(h.bot.s, "guild-1", "Guild")

	type option struct {
		Type         int
		Name         string
		Required     bool
		ChannelTypes []int `json:"channel_types"`
		Choices      []struct{ Name, Value string }
		Options      []option
	}
	var cmds []struct {
		Name        string
		Permissions string `json:"default_member_permissions"`
		Options     []option
	}
	body := h.discord.all()[0].Body
	if err := json.Unmarshal([]byte(body), &cmds); err != nil {
		t.Fatalf("body = %s (%v)", body, err)
	}
	for _, c := range cmds {
		if c.Name != "channels" {
			if c.Permissions != "" {
				t.Errorf("/%s should stay open to everyone, got permissions %s", c.Name, c.Permissions)
			}
			continue
		}
		if c.Permissions != "32" { // Manage Server
			t.Errorf("permissions = %q, want Manage Server (32)", c.Permissions)
		}
		if len(c.Options) != 2 || c.Options[0].Name != "show" || c.Options[1].Name != "set" || len(c.Options[1].Options) != 2 {
			t.Fatalf("subcommands = %+v", c.Options)
		}
		messages, channel := c.Options[1].Options[0], c.Options[1].Options[1]
		if messages.Name != "messages" || !messages.Required || len(messages.Choices) != 1 ||
			messages.Choices[0].Name != "Weekly listening digest" || messages.Choices[0].Value != "listening-digest" {
			t.Errorf("messages option = %+v", messages)
		}
		// 0 is a text channel, 5 an announcement channel.
		if channel.Name != "channel" || !channel.Required || len(channel.ChannelTypes) != 2 ||
			channel.ChannelTypes[0] != 0 || channel.ChannelTypes[1] != 5 {
			t.Errorf("channel option = %+v", channel)
		}
		return
	}
	t.Fatalf("/channels is not registered: %s", body)
}
