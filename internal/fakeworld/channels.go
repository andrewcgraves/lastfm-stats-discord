package fakeworld

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Permission bits.
// https://discord.com/developers/docs/topics/permissions#permissions-bitwise-permission-flags
const (
	permManageServer = 1 << 5
	permViewChannel  = 1 << 10
	permSendMessages = 1 << 11
	permEmbedLinks   = 1 << 14
	permAttachFiles  = 1 << 15

	// everyone is what the server's @everyone role allows.
	everyone = permViewChannel | permSendMessages | permEmbedLinks | permAttachFiles
	// manager is what the member who manages the server may do on top.
	manager = everyone | permManageServer
)

// ManagerID is the only member who has Manage Server.
const ManagerID = "3001"

const channelText = 0

// commandChannel is where members use slash commands: the default channel.
const commandChannel = "music"

// Channel is a text channel of the server.
type Channel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Denied holds the permissions the channel takes away from @everyone, and
	// so from the bot.
	Denied int64 `json:"denied,omitempty"`
}

func startingChannels(defaultID string) []Channel {
	return []Channel{
		{ID: defaultID, Name: commandChannel},
		{ID: "710000000000000002", Name: "stats"},
		{ID: "710000000000000003", Name: "read-only", Denied: permSendMessages | permEmbedLinks | permAttachFiles},
	}
}

// object is the channel the way the gateway describes it.
func (c Channel) object() map[string]any {
	overwrites := []any{}
	if c.Denied != 0 {
		overwrites = append(overwrites, map[string]any{"id": guildID, "type": 0, "allow": "0", "deny": strconv.FormatInt(c.Denied, 10)})
	}
	return map[string]any{"id": c.ID, "guild_id": guildID, "type": channelText, "name": c.Name, "permission_overwrites": overwrites}
}

// guildObject is what GUILD_CREATE carries. Discord lists every channel, also
// the ones the bot may not use, and of the members at least the bot itself.
func (w *World) guildObject() map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	channels := []any{}
	for _, c := range w.channels {
		channels = append(channels, c.object())
	}
	joined := time.Now().UTC()
	return map[string]any{
		"id": guildID, "name": guildName, "unavailable": false, "member_count": 5, "joined_at": joined, "owner_id": ManagerID,
		"channels": channels,
		"roles":    []any{map[string]any{"id": guildID, "name": "@everyone", "permissions": strconv.Itoa(everyone)}},
		"members":  []any{map[string]any{"user": botUser(), "roles": []any{}, "joined_at": joined}},
		"emojis":   []any{}, "presences": []any{}, "voice_states": []any{}, "threads": []any{},
	}
}

// postable returns the channel the bot wants to post in, or Discord's refusal.
func (w *World) postable(id string) (Channel, *apiError) {
	w.mu.Lock()
	defer w.mu.Unlock()
	i := slices.IndexFunc(w.channels, func(c Channel) bool { return c.ID == id })
	switch {
	case i < 0:
		// Posting to a channel that somebody deleted is how a bot finds out, so
		// that is not the bot's mistake.
		return Channel{}, &apiError{status: http.StatusNotFound, code: 10003, message: "Unknown Channel", blameless: w.deleted[id]}
	case w.channels[i].Denied&permViewChannel != 0:
		return Channel{}, &apiError{status: http.StatusForbidden, code: 50001, message: "Missing Access"}
	case w.channels[i].Denied&(permSendMessages|permEmbedLinks|permAttachFiles) != 0:
		return Channel{}, &apiError{status: http.StatusForbidden, code: 50013, message: "Missing Permissions"}
	}
	return w.channels[i], nil
}

// deleteChannel removes a channel for good and tells the bot, if it is online.
func (w *World) deleteChannel(name string) error {
	w.mu.Lock()
	i := slices.IndexFunc(w.channels, func(c Channel) bool { return c.Name == name })
	if i < 0 {
		defer w.mu.Unlock()
		return fmt.Errorf("the server has no channel %q; it has %s", name, channelNames(w.channels))
	}
	gone := w.channels[i]
	w.channels = slices.Delete(w.channels, i, i+1)
	w.deleted[gone.ID] = true
	s := w.online
	w.mu.Unlock()
	if s == nil {
		return nil
	}
	return w.dispatch(s, "CHANNEL_DELETE", gone.object())
}

func channelNames(channels []Channel) string {
	var names []string
	for _, c := range channels {
		names = append(names, "#"+c.Name)
	}
	return strings.Join(names, ", ")
}

// permissionsOf returns what a member may do in the server.
func permissionsOf(user string) int64 {
	if user == ManagerID {
		return manager
	}
	return everyone
}

// offered reports why the Discord app would hide c from user, if it would.
func offered(c Command, user string) error {
	if c.DefaultMemberPermissions == nil {
		return nil
	}
	need, err := strconv.ParseInt(*c.DefaultMemberPermissions, 10, 64)
	if err != nil {
		return err
	}
	// 0 hides the command from everyone but administrators, and there are none.
	if need == 0 || permissionsOf(user)&need != need {
		return fmt.Errorf("the Discord app does not offer /%s to member %s, who lacks its permissions (%d). Member %s has Manage Server", c.Name, user, need, ManagerID)
	}
	return nil
}

// chosen is a finished slash command: the options as Discord nests them, and
// the channels they mention.
type chosen struct {
	options  []Option
	channels []Channel
}

// fillCommand fills in typed, which is a command name and any subcommands.
func fillCommand(c Command, typed []string, given map[string]string, channels []Channel) (chosen, error) {
	level, path := c.Options, []CommandOption{}
	for _, word := range typed[1:] {
		i := slices.IndexFunc(level, func(o CommandOption) bool { return o.Name == word && isSubcommand(o.Type) })
		if i < 0 {
			return chosen{}, fmt.Errorf("/%s has no subcommand %s", c.Name, word)
		}
		path = append(path, level[i])
		level = level[i].Options
	}
	if len(level) > 0 && isSubcommand(level[0].Type) {
		var names []string
		for _, o := range level {
			names = append(names, o.Name)
		}
		return chosen{}, fmt.Errorf("/%s needs a subcommand: %s", strings.Join(typed, " "), strings.Join(names, ", "))
	}
	out, err := fillOptions(strings.Join(typed, " "), level, given, channels)
	for _, o := range slices.Backward(path) {
		out.options = []Option{{Name: o.Name, Type: o.Type, Options: out.options}}
	}
	return out, err
}

func isSubcommand(optionType int) bool {
	return optionType == optionSubcommand || optionType == optionGroup
}

func fillChannel(o CommandOption, name string, channels []Channel) (Channel, error) {
	if len(o.ChannelTypes) > 0 && !slices.Contains(o.ChannelTypes, channelText) {
		return Channel{}, fmt.Errorf("%s does not accept text channels, and this server has no others", o.Name)
	}
	i := slices.IndexFunc(channels, func(c Channel) bool { return c.Name == strings.TrimPrefix(name, "#") })
	if i < 0 {
		return Channel{}, fmt.Errorf("the server has no channel %q for %s; it has %s", name, o.Name, channelNames(channels))
	}
	return channels[i], nil
}

// fillChoice returns the value behind the label a member picks.
func fillChoice(o CommandOption, label string) (any, error) {
	var labels []string
	for _, c := range o.Choices {
		if c.Name == label {
			return c.Value, nil
		}
		labels = append(labels, strconv.Quote(c.Name))
	}
	return nil, errors.New("the choices for " + o.Name + " are " + strings.Join(labels, ", "))
}
