package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/digest"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/trace"
	"github.com/bwmarrin/discordgo"
)

type commandHandler func(ctx context.Context, s *discordgo.Session, i *discordgo.InteractionCreate, log *slog.Logger)

// linkCommand is the slash command that links an account on one service.
type linkCommand struct {
	service listens.Service
	name    string
	option  string
}

var linkCommands = []linkCommand{
	{service: listens.LastFM, name: "link-lastfm", option: "lastfm-username"},
	{service: listens.ListenBrainz, name: "link-listenbrainz", option: "listenbrainz-username"},
}

// commandSet returns the slash commands to register and their handlers: one
// link command per configured service, plus the service-independent ones.
func (b *Bot) commandSet() ([]*discordgo.ApplicationCommand, map[string]commandHandler) {
	cmds := []*discordgo.ApplicationCommand{{Name: "ping", Description: "Ping test command"}}
	handlers := map[string]commandHandler{"ping": b.handlePing}
	for _, lc := range linkCommands {
		if _, ok := b.sources[lc.service]; !ok {
			continue
		}
		label := lc.service.Label()
		cmds = append(cmds, &discordgo.ApplicationCommand{
			Name:        lc.name,
			Description: fmt.Sprintf("Link your %s account to your Discord account", label),
			Options: []*discordgo.ApplicationCommandOption{{
				Type:        discordgo.ApplicationCommandOptionString,
				Name:        lc.option,
				Description: label + " username",
				Required:    true,
				MaxLength:   64,
			}},
		})
		handlers[lc.name] = b.linkHandler(lc.service)
	}
	cmds = append(cmds, &discordgo.ApplicationCommand{
		Name:        "manual-trigger",
		Description: "Post this week's listening digest now",
	})
	handlers["manual-trigger"] = b.handleManualTrigger
	cmds = append(cmds, channelsCommand())
	handlers["channels"] = b.handleChannels
	return cmds, handlers
}

// Interaction tokens are valid for 15 minutes; leave headroom to reply.
const interactionBudget = 13 * time.Minute

func (b *Bot) handlePing(_ context.Context, s *discordgo.Session, i *discordgo.InteractionCreate, log *slog.Logger) {
	// discordgo's HeartbeatLatency reads a field it guards with a private
	// lock, which races with its heartbeat goroutine. Time the reply instead.
	start := time.Now()
	b.respond(s, i, log, &discordgo.InteractionResponseData{Content: "Pong..."})
	b.editResponse(s, i, log, fmt.Sprintf("Pong... (round trip %s)", time.Since(start).Round(time.Millisecond)))
}

// linkHandler links the caller's Discord account to an account on service,
// replacing any earlier link.
func (b *Bot) linkHandler(service listens.Service) commandHandler {
	label := service.Label()
	return func(ctx context.Context, s *discordgo.Session, i *discordgo.InteractionCreate, log *slog.Logger) {
		if !b.deferResponse(s, i, log, false) {
			return
		}
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()

		user := interactionUser(i)
		discordID, err := strconv.ParseInt(user.ID, 10, 64)
		if err != nil {
			log.Error("parsing discord user id", "id", user.ID, "err", err)
			b.editResponse(s, i, log, "Couldn't work out who you are. Please try again.")
			return
		}

		var name string
		if opts := i.ApplicationCommandData().Options; len(opts) > 0 {
			name = strings.TrimSpace(opts[0].StringValue())
		}
		if name == "" {
			b.editResponse(s, i, log, fmt.Sprintf("Please give me your %s username.", label))
			return
		}

		canonical, err := b.sources[service].Lookup(ctx, name)
		switch {
		case errors.Is(err, listens.ErrUserNotFound):
			b.editResponse(s, i, log, fmt.Sprintf("I couldn't find a %s user called `%s`. Check the spelling and try again.", label, name))
			return
		case err != nil:
			log.Error("looking up user", "service", service, "user", name, "err", err)
			b.editResponse(s, i, log, fmt.Sprintf("%s isn't responding right now. Please try again in a few minutes.", label))
			return
		}
		account, err := listens.NewAccount(service, canonical)
		if err == nil {
			err = b.store.LinkUser(ctx, store.User{DiscordID: discordID, Account: account})
		}
		if err != nil {
			log.Error("saving link", "service", service, "user", canonical, "err", err)
			b.editResponse(s, i, log, "There was an unexpected error saving your link. Please try again.")
			return
		}
		log.Info("linked account", "service", service, "user", canonical)
		b.editResponse(s, i, log, fmt.Sprintf("(<@%d>) :link: (%s)", discordID, digest.Escape(canonical)))
	}
}

func (b *Bot) handleManualTrigger(ctx context.Context, s *discordgo.Session, i *discordgo.InteractionCreate, log *slog.Logger) {
	if !b.digestMu.TryLock() {
		b.respond(s, i, log, &discordgo.InteractionResponseData{
			Content: "A digest is already being generated, hang tight.",
			Flags:   discordgo.MessageFlagsEphemeral,
		})
		return
	}
	defer b.digestMu.Unlock()

	if !b.deferResponse(s, i, log, false) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, interactionBudget)
	defer cancel()

	d, err := b.digest.Build(ctx)
	if err != nil {
		log.Error("building digest", "err", err)
		b.editResponse(s, i, log, "I couldn't build the digest right now. Please try again in a few minutes.")
		return
	}

	msgs := d.Messages()
	if len(msgs) == 0 {
		b.editResponse(s, i, log, "Nothing to report this week.")
		return
	}
	first := msgs[0]
	if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{
		Embeds: &first.Embeds,
		Files:  first.Files,
	}, discordgo.WithContext(ctx)); err != nil {
		log.Error("sending digest response", "err", err)
		return
	}
	for _, m := range msgs[1:] {
		if _, err := s.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{
			Embeds: m.Embeds,
			Files:  m.Files,
		}, discordgo.WithContext(ctx)); err != nil {
			log.Error("sending digest follow-up", "err", err)
			return
		}
	}
}

// RunScheduledDigest builds the digest and posts it to the channel chosen
// with /channels, which it looks up on each run so a change needs no restart.
// It is safe to call from the scheduler: it never panics and logs every failure.
func (b *Bot) RunScheduledDigest(ctx context.Context) {
	log := b.log.With("job", "weekly-digest")
	ctx, end := trace.Start(ctx, "weekly digest")
	var err error
	defer func() {
		if r := recover(); r != nil {
			log.Error("weekly digest panicked", "panic", r)
			err = fmt.Errorf("panic: %v", r)
		}
		end(err)
	}()

	b.digestMu.Lock()
	defer b.digestMu.Unlock()

	log.Info("weekly digest started")
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()

	var d *digest.Digest
	err = retry(ctx, log, "building weekly digest", func() (bool, error) {
		var err error
		d, err = b.digest.Build(ctx)
		return true, err
	}, maxAttempts(3), backoffFrom(time.Minute, 5*time.Minute))
	if err != nil {
		if parent.Err() != nil {
			log.Warn("weekly digest abandoned because the bot is stopping")
			return
		}
		log.Error("weekly digest failed", "err", err)
		notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, _ = b.s.ChannelMessageSend(b.channelFor(notifyCtx, log, store.ListeningDigest),
			"I couldn't build this week's digest. Try `/manual-trigger` later.",
			discordgo.WithContext(notifyCtx))
		return
	}
	channelID := b.channelFor(ctx, log, store.ListeningDigest)
	err = b.PostDigest(ctx, channelID, d)
	if rejected(err) && channelID != b.channelID {
		// The chosen channel was deleted, or the bot lost access to it.
		log.Warn("can't post in the configured channel; using the default", "channel", channelID, "default", b.channelID, "err", err)
		_, _ = b.s.ChannelMessageSend(b.channelID,
			fmt.Sprintf("I can't post in <#%s> any more, so this week's digest is here. Choose another channel with `/channels set`.", channelID),
			discordgo.WithContext(ctx))
		err = b.PostDigest(ctx, b.channelID, d)
	}
	if err != nil {
		log.Error("posting weekly digest", "err", err)
		return
	}
	log.Info("weekly digest posted", "embeds", len(d.Embeds))
}

// PostDigest sends d to channelID, retrying each message on failure.
func (b *Bot) PostDigest(ctx context.Context, channelID string, d *digest.Digest) error {
	for idx := range d.Messages() {
		err := retry(ctx, b.log, "posting digest message", func() (retryable bool, err error) {
			ctx, end := trace.Start(ctx, "discord post message", slog.Int("message", idx+1))
			defer func() { end(err) }()
			// Rebuild so attachment readers start from the beginning on retries.
			msg := d.Messages()[idx]
			_, err = b.s.ChannelMessageSendComplex(channelID, msg, discordgo.WithContext(ctx))
			return !rejected(err), err
		}, maxAttempts(5), backoffFrom(5*time.Second, time.Minute))
		if err != nil {
			return fmt.Errorf("message %d: %w", idx+1, err)
		}
	}
	return nil
}

// rejected reports whether Discord refused a request for good, such as for
// missing permissions or a deleted channel, so that retrying won't help.
func rejected(err error) bool {
	var rest *discordgo.RESTError
	return errors.As(err, &rest) && rest.Response != nil && rest.Response.StatusCode >= 400 &&
		rest.Response.StatusCode < 500 && rest.Response.StatusCode != http.StatusTooManyRequests
}

func (b *Bot) respond(s *discordgo.Session, i *discordgo.InteractionCreate, log *slog.Logger, data *discordgo.InteractionResponseData) {
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: data,
	}, discordgo.WithContext(b.ctx))
	if err != nil {
		log.Error("responding to interaction", "err", err)
	}
}

// deferResponse acknowledges the interaction within Discord's 3 second window
// so slow work can follow. It reports whether the acknowledgement succeeded.
func (b *Bot) deferResponse(s *discordgo.Session, i *discordgo.InteractionCreate, log *slog.Logger, ephemeral bool) bool {
	data := &discordgo.InteractionResponseData{}
	if ephemeral {
		data.Flags = discordgo.MessageFlagsEphemeral
	}
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
		Data: data,
	}, discordgo.WithContext(b.ctx))
	if err != nil {
		log.Error("deferring interaction response", "err", err)
		return false
	}
	return true
}

func (b *Bot) editResponse(s *discordgo.Session, i *discordgo.InteractionCreate, log *slog.Logger, content string) {
	if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &content}, discordgo.WithContext(b.ctx)); err != nil {
		log.Error("editing interaction response", "err", err)
	}
}

// respondError tells the user something failed, whether or not the
// interaction has already been acknowledged.
func (b *Bot) respondError(s *discordgo.Session, i *discordgo.InteractionCreate, content string) {
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: content, Flags: discordgo.MessageFlagsEphemeral},
	})
	if err != nil {
		_, _ = s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &content})
	}
}
