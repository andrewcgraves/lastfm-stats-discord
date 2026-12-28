package main

import (
	"context"
	"net"
	"os"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/fakeworld"
)

// serveWorld runs the fake world with the settings from compose.verify.yaml.
func serveWorld(ctx context.Context) error {
	authority, err := fakeworld.LoadAuthority(os.Getenv("CA_DIR"))
	if err != nil {
		return err
	}
	var lc net.ListenConfig
	proxy, err := lc.Listen(ctx, "tcp", ":3128")
	if err != nil {
		return err
	}
	control, err := lc.Listen(ctx, "tcp", ":8081")
	if err != nil {
		return err
	}
	return fakeworld.New(fakeworld.Config{
		Authority:  authority,
		Token:      os.Getenv("DISCORD_TOKEN"),
		ChannelID:  os.Getenv("CHANNEL_ID"),
		LastFMKey:  os.Getenv("LASTFM_API_KEY"),
		BotHealthz: os.Getenv("BOT_HEALTHZ"),
	}).Serve(ctx, proxy, control)
}
