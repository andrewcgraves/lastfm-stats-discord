package bot

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
)

// Discord caps an application's description (the bot's About Me) at 400 characters.
const maxDescription = 400

const versionPrefix = "Version: "

// currentApplication is the bot's own application. discordgo's Application
// helpers use the OAuth2 endpoints, which a bot token cannot edit.
var currentApplication = discordgo.EndpointApplication("@me")

// showVersion writes the running version into the last line of the bot's
// About Me, keeping whatever text the owner wrote above it.
func (b *Bot) showVersion() error {
	body, err := b.s.RequestWithBucketID("GET", currentApplication, nil, currentApplication, discordgo.WithContext(b.ctx))
	if err != nil {
		return err
	}
	var app struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(body, &app); err != nil {
		return err
	}
	desc, err := withVersion(app.Description, displayVersion(b.version))
	if err != nil || desc == app.Description {
		return err
	}
	_, err = b.s.RequestWithBucketID("PATCH", currentApplication, map[string]string{"description": desc}, currentApplication, discordgo.WithContext(b.ctx))
	return err
}

// withVersion replaces the version line at the end of desc, or adds one.
func withVersion(desc, version string) (string, error) {
	text := strings.TrimRight(desc, " \n")
	if i := strings.LastIndex(text, "\n"); strings.HasPrefix(text[i+1:], versionPrefix) {
		text = strings.TrimRight(text[:i+1], " \n")
	}
	line := versionPrefix + version
	if text != "" {
		line = text + "\n\n" + line
	}
	if n := utf8.RuneCountInString(line); n > maxDescription {
		return "", fmt.Errorf("description would be %d characters, over Discord's limit of %d", n, maxDescription)
	}
	return line, nil
}

// displayVersion shortens a full git commit hash the way git does.
func displayVersion(v string) string {
	if len(v) == 40 && strings.Trim(v, "0123456789abcdef") == "" {
		return v[:7]
	}
	return v
}
