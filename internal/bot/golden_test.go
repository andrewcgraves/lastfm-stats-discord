package bot

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/digest"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/golden"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/bwmarrin/discordgo"
)

// The slash commands as Discord's command picker shows them.
func TestCommandsGolden(t *testing.T) {
	h := newHarness(t)
	h.discord.respond = func(recorded) (int, string) { return http.StatusOK, `[]` }
	h.bot.s.State.User = &discordgo.User{ID: "app-1"}
	h.bot.registerCommands(h.bot.s, "guild-1", "Guild")
	golden.Assert(t, "commands.golden.json", json.RawMessage(h.discord.all()[0].Body))
}

// Everything each command sends back to Discord, in order.
func TestRepliesGolden(t *testing.T) {
	link := command("link-listenbrainz", usernameOpt("listenbrainz-username", "al_ice"))
	type call struct {
		Request string          `json:"request"`
		Body    json.RawMessage `json:"body"`
	}
	replies := map[string][]call{}
	for name, tc := range map[string]struct {
		in    *discordgo.InteractionCreate
		setup func(h *harness)
	}{
		"ping":           {in: command("ping")},
		"link":           {in: link, setup: func(h *harness) { h.sources[listens.ListenBrainz].canonical = "Al_Ice" }},
		"link not found": {in: link, setup: func(h *harness) { h.sources[listens.ListenBrainz].err = listens.ErrUserNotFound }},
		"link service down": {in: link, setup: func(h *harness) {
			h.sources[listens.ListenBrainz].err = errors.New("timeout")
		}},
		"link database down": {in: link, setup: func(h *harness) { h.store.err = errors.New("down") }},
		"link blank name":    {in: command("link-lastfm", usernameOpt("lastfm-username", "  "))},
		"link no option":     {in: command("link-lastfm")},
		"manual trigger":     {in: command("manual-trigger")},
		"manual trigger failed": {in: command("manual-trigger"), setup: func(h *harness) {
			h.digest.fn = func(int) (*digest.Digest, error) { return nil, errors.New("down") }
		}},
		"manual trigger crashed": {in: command("manual-trigger"), setup: func(h *harness) {
			h.digest.fn = func(int) (*digest.Digest, error) { panic("boom") }
		}},
		"manual trigger while busy": {in: command("manual-trigger"), setup: func(h *harness) {
			h.bot.digestMu.Lock()
			t.Cleanup(h.bot.digestMu.Unlock)
		}},
		"channels show": {in: showCommand(), setup: func(h *harness) { joinGuild(t, h, canPost) }},
		"channels set":  {in: setCommand("chan-2"), setup: func(h *harness) { joinGuild(t, h, canPost) }},
		"channels set without permission": {in: setCommand("chan-2"), setup: func(h *harness) {
			joinGuild(t, h, discordgo.PermissionViewChannel)
		}},
	} {
		synctest.Test(t, func(t *testing.T) { // the fake clock makes ping's round trip 0s
			h := newHarness(t)
			if tc.setup != nil {
				tc.setup(h)
			}
			h.bot.onInteraction(h.bot.s, tc.in)
			for _, r := range h.discord.all() {
				replies[name] = append(replies[name], call{r.Method + " " + r.Path, json.RawMessage(r.Body)})
			}
		})
	}
	golden.Assert(t, "replies.golden.json", replies)
}
