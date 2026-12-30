package bot

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/trace"
	"github.com/bwmarrin/discordgo"
)

// feeds lists what /channels can configure. A feed added here appears in the
// command's choices and in its replies.
var feeds = []struct {
	feed  store.Feed
	label string
}{
	{feed: store.ListeningDigest, label: "Weekly listening digest"},
}

// postPermissions are what the bot needs in a channel to post there.
var postPermissions = []struct {
	bit  int64
	name string
}{
	{discordgo.PermissionViewChannel, "View Channel"},
	{discordgo.PermissionSendMessages, "Send Messages"},
	{discordgo.PermissionEmbedLinks, "Embed Links"},
	{discordgo.PermissionAttachFiles, "Attach Files"},
}

func channelsCommand() *discordgo.ApplicationCommand {
	// Discord enforces this, and lets server owners change it under
	// Integrations, so the handler does not check it again.
	manageServer := int64(discordgo.PermissionManageGuild)
	var choices []*discordgo.ApplicationCommandOptionChoice
	for _, f := range feeds {
		choices = append(choices, &discordgo.ApplicationCommandOptionChoice{Name: f.label, Value: string(f.feed)})
	}
	return &discordgo.ApplicationCommand{
		Name:                     "channels",
		Description:              "Choose which channel I post each kind of message to",
		DefaultMemberPermissions: &manageServer,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Name:        "show",
				Description: "Show where each kind of message is posted",
			},
			{
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Name:        "set",
				Description: "Change where one kind of message is posted",
				Options: []*discordgo.ApplicationCommandOption{
					{
						Type:        discordgo.ApplicationCommandOptionString,
						Name:        "messages",
						Description: "Which messages to move",
						Required:    true,
						Choices:     choices,
					},
					{
						Type:         discordgo.ApplicationCommandOptionChannel,
						Name:         "channel",
						Description:  "Where to post them",
						Required:     true,
						ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText, discordgo.ChannelTypeGuildNews},
					},
				},
			},
		},
	}
}

func (b *Bot) handleChannels(ctx context.Context, s *discordgo.Session, i *discordgo.InteractionCreate, log *slog.Logger) {
	if !b.deferResponse(s, i, log, true) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	b.editResponse(s, i, log, b.channelsReply(ctx, s, i, log))
}

// channelsReply runs the /channels subcommand and returns what to tell the user.
func (b *Bot) channelsReply(ctx context.Context, s *discordgo.Session, i *discordgo.InteractionCreate, log *slog.Logger) string {
	// Every server the bot is in shares one digest and one member list, so an
	// admin of another server must not be able to redirect it.
	const wrongServer = "`/channels` only works in the server I post to."
	if i.GuildID == "" {
		return wrongServer
	}
	home, err := b.homeGuild(ctx, s)
	if err != nil {
		log.Error("finding the home server", "channel", b.channelID, "err", err)
		return "I couldn't check which server I post to. Please try again in a few minutes."
	}
	if i.GuildID != home {
		return wrongServer
	}

	sub := i.ApplicationCommandData().Options[0]
	if sub.Name == "show" {
		return b.showChannels(ctx, log)
	}
	feed := store.Feed(sub.GetOption("messages").StringValue())
	channelID := sub.GetOption("channel").ChannelValue(nil).ID
	return b.setChannel(ctx, s, log, feed, channelID)
}

// homeGuild returns the server the default channel belongs to.
func (b *Bot) homeGuild(ctx context.Context, s *discordgo.Session) (string, error) {
	if ch, err := s.State.Channel(b.channelID); err == nil {
		return ch.GuildID, nil
	}
	ctx, end := trace.Start(ctx, "discord get channel")
	ch, err := s.Channel(b.channelID, discordgo.WithContext(ctx))
	end(err)
	if err != nil {
		return "", err
	}
	return ch.GuildID, nil
}

func (b *Bot) showChannels(ctx context.Context, log *slog.Logger) string {
	channels, err := b.store.Channels(ctx)
	if err != nil {
		log.Error("reading channels", "err", err)
		return "There was an unexpected error reading the channels. Please try again."
	}
	var lines []string
	for _, f := range feeds {
		if id, ok := channels[f.feed]; ok {
			lines = append(lines, fmt.Sprintf("%s: <#%s>", f.label, id))
		} else {
			lines = append(lines, fmt.Sprintf("%s: <#%s> (default)", f.label, b.channelID))
		}
	}
	return strings.Join(lines, "\n")
}

func (b *Bot) setChannel(ctx context.Context, s *discordgo.Session, log *slog.Logger, feed store.Feed, channelID string) string {
	// Find out now rather than when the next scheduled post fails. discordgo
	// already counts Administrator as having every permission.
	perms, err := botPermissions(ctx, s, channelID)
	if err != nil {
		log.Error("checking channel permissions", "channel", channelID, "err", err)
		// Discord refuses the lookup itself when the bot cannot see the channel.
		return fmt.Sprintf("I couldn't check <#%s>, so nothing was changed. Make sure I can view that channel, then try again.", channelID)
	}
	var missing []string
	for _, p := range postPermissions {
		if perms&p.bit == 0 {
			missing = append(missing, p.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Sprintf("I can't post in <#%s>, so nothing was changed. I'm missing these permissions there: %s.", channelID, strings.Join(missing, ", "))
	}

	if err := b.store.SetChannel(ctx, feed, channelID); err != nil {
		log.Error("saving channel", "feed", feed, "channel", channelID, "err", err)
		return "There was an unexpected error saving the channel. Please try again."
	}
	log.Info("channel set", "feed", feed, "channel", channelID)
	return fmt.Sprintf("%s: now posted in <#%s>.", feedLabel(feed), channelID)
}

// botPermissions returns what the bot may do in a channel. It asks Discord only
// for what the gateway has not already said.
func botPermissions(ctx context.Context, s *discordgo.Session, channelID string) (perms int64, err error) {
	ctx, end := trace.Start(ctx, "discord channel permissions")
	defer func() { end(err) }()
	return s.UserChannelPermissions(s.State.User.ID, channelID, discordgo.WithContext(ctx))
}

func feedLabel(feed store.Feed) string {
	for _, f := range feeds {
		if f.feed == feed {
			return f.label
		}
	}
	return string(feed)
}

// channelFor returns the channel to post feed to. When the choice cannot be
// read it returns the default channel: a misplaced post beats a lost one.
func (b *Bot) channelFor(ctx context.Context, log *slog.Logger, feed store.Feed) string {
	// A database that hangs must leave the caller time to post.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var channels map[store.Feed]string
	err := retry(ctx, log, "reading channels", func() (bool, error) {
		var err error
		channels, err = b.store.Channels(ctx)
		return true, err
	}, maxAttempts(3), backoffFrom(time.Second, 2*time.Second))
	if err != nil {
		log.Warn("couldn't read the configured channel; using the default", "feed", feed, "channel", b.channelID, "err", err)
		return b.channelID
	}
	if id, ok := channels[feed]; ok {
		return id
	}
	return b.channelID
}
