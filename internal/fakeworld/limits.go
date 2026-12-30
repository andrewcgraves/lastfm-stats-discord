package fakeworld

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Discord's documented limits.
// https://discord.com/developers/docs/resources/message#embed-object-embed-limits
// https://discord.com/developers/docs/interactions/application-commands#application-command-object
const (
	maxContent     = 2000
	maxEmbeds      = 10
	maxEmbedChars  = 6000
	maxTitle       = 256
	maxDescription = 4096
	maxFields      = 25
	maxFieldName   = 256
	maxFieldValue  = 1024
	maxFooter      = 2048
	maxAuthor      = 256
	maxUpload      = 10 << 20
	maxAboutMe     = 400

	maxCommands           = 100
	maxOptions            = 25
	maxChoices            = 25
	maxCommandDescription = 100
	maxOptionLength       = 6000
	maxChoiceLength       = 100
)

// Embed is a rich embed, as far as this world looks at one.
type Embed struct {
	Title       string  `json:"title,omitempty"`
	Description string  `json:"description,omitempty"`
	URL         string  `json:"url,omitempty"`
	Color       int     `json:"color,omitempty"`
	Footer      *Footer `json:"footer,omitempty"`
	Author      *Author `json:"author,omitempty"`
	Image       *Media  `json:"image,omitempty"`
	Thumbnail   *Media  `json:"thumbnail,omitempty"`
	Fields      []Field `json:"fields,omitempty"`
}

// Footer is an embed's footer.
type Footer struct {
	Text string `json:"text"`
}

// Author is an embed's author line.
type Author struct {
	Name string `json:"name"`
}

// Media is an embed's image or thumbnail.
type Media struct {
	URL string `json:"url"`
}

// Field is one name and value in an embed.
type Field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Command is an application command.
type Command struct {
	ID          string          `json:"id"`
	Type        int             `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Options     []CommandOption `json:"options,omitempty"`
	// DefaultMemberPermissions is a permission bit set. The app hides the
	// command from members without them.
	DefaultMemberPermissions *string `json:"default_member_permissions,omitempty"`
}

// CommandOption is one option of a Command.
type CommandOption struct {
	Type         int             `json:"type"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Required     bool            `json:"required,omitempty"`
	MinLength    *int            `json:"min_length,omitempty"`
	MaxLength    *int            `json:"max_length,omitempty"`
	ChannelTypes []int           `json:"channel_types,omitempty"`
	Choices      []Choice        `json:"choices,omitempty"`
	Options      []CommandOption `json:"options,omitempty"`
}

// Choice is one allowed value of a CommandOption.
type Choice struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

const (
	commandChatInput = 1
	optionSubcommand = 1
	optionGroup      = 2
	optionString     = 3
	optionChannel    = 7
	optionLastType   = 11
)

// apiError is a refusal in Discord's shape.
type apiError struct {
	status  int
	code    int
	message string
	// blameless marks a refusal the bot had no way to see coming.
	blameless bool
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%d (code %d): %s", e.status, e.code, e.message)
}

func invalidForm(field, format string, args ...any) *apiError {
	return &apiError{status: http.StatusBadRequest, code: 50035, message: "Invalid Form Body: " + field + ": " + fmt.Sprintf(format, args...)}
}

func tooLong(field, s string, limit int) *apiError {
	if n := utf8.RuneCountInString(s); n > limit {
		return invalidForm(field, "Must be %d or fewer in length. It is %d.", limit, n)
	}
	return nil
}

func firstError(errs ...*apiError) *apiError {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// checkMessage enforces the limits on a whole message. uploaded holds the
// names of its attachments.
func checkMessage(content string, embeds []Embed, uploaded map[string]bool) *apiError {
	if strings.TrimSpace(content) == "" && len(embeds) == 0 && len(uploaded) == 0 {
		return &apiError{status: http.StatusBadRequest, code: 50006, message: "Cannot send an empty message"}
	}
	if err := tooLong("content", content, maxContent); err != nil {
		return err
	}
	if len(embeds) > maxEmbeds {
		return invalidForm("embeds", "Must be %d or fewer in length. It is %d.", maxEmbeds, len(embeds))
	}
	total := 0
	for i, e := range embeds {
		n, err := checkEmbed(fmt.Sprintf("embeds[%d]", i), e, uploaded)
		if err != nil {
			return err
		}
		total += n
	}
	if total > maxEmbedChars {
		return invalidForm("embeds", "Embed size exceeds maximum size of %d. It is %d.", maxEmbedChars, total)
	}
	return nil
}

// checkEmbed also returns how many characters e adds to the message's total.
func checkEmbed(at string, e Embed, uploaded map[string]bool) (chars int, err *apiError) {
	if e.Title == "" && e.Description == "" && e.Image == nil && e.Thumbnail == nil && e.Author == nil && e.Footer == nil && len(e.Fields) == 0 {
		return 0, invalidForm(at+".description", "This field is required")
	}
	if len(e.Fields) > maxFields {
		return 0, invalidForm(at+".fields", "Must be %d or fewer in length. It is %d.", maxFields, len(e.Fields))
	}
	if e.Color < 0 || e.Color > 0xFFFFFF {
		return 0, invalidForm(at+".color", "%d is not a color", e.Color)
	}
	err = firstError(
		tooLong(at+".title", e.Title, maxTitle),
		tooLong(at+".description", e.Description, maxDescription),
		checkURL(at+".url", e.URL, nil),
	)
	chars = utf8.RuneCountInString(e.Title) + utf8.RuneCountInString(e.Description)
	if e.Footer != nil {
		err = firstError(err, tooLong(at+".footer.text", e.Footer.Text, maxFooter))
		chars += utf8.RuneCountInString(e.Footer.Text)
	}
	if e.Author != nil {
		err = firstError(err, tooLong(at+".author.name", e.Author.Name, maxAuthor))
		chars += utf8.RuneCountInString(e.Author.Name)
	}
	if e.Image != nil {
		err = firstError(err, checkURL(at+".image.url", e.Image.URL, uploaded))
	}
	if e.Thumbnail != nil {
		err = firstError(err, checkURL(at+".thumbnail.url", e.Thumbnail.URL, uploaded))
	}
	for i, f := range e.Fields {
		field := fmt.Sprintf("%s.fields[%d]", at, i)
		if f.Name == "" || f.Value == "" {
			err = firstError(err, invalidForm(field, "name and value are required"))
		}
		err = firstError(err, tooLong(field+".name", f.Name, maxFieldName), tooLong(field+".value", f.Value, maxFieldValue))
		chars += utf8.RuneCountInString(f.Name) + utf8.RuneCountInString(f.Value)
	}
	return chars, err
}

// checkURL accepts web addresses, and attachment:// references that resolve.
// Discord may accept a reference that does not resolve and show no picture.
// The world refuses it, because the member loses the picture either way.
func checkURL(field, url string, uploaded map[string]bool) *apiError {
	if name, ok := strings.CutPrefix(url, "attachment://"); ok {
		if !uploaded[name] {
			return invalidForm(field, "The referenced attachment %q was not found", name)
		}
		return nil
	}
	if url != "" && !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return invalidForm(field, "Scheme of %q must be one of ('http', 'https').", url)
	}
	return nil
}

var commandName = regexp.MustCompile(`^[-_'\p{L}\p{N}\p{Devanagari}\p{Thai}]{1,32}$`)

func checkName(field, name string) *apiError {
	if !commandName.MatchString(name) || strings.ToLower(name) != name {
		return invalidForm(field, "Command name %q is invalid", name)
	}
	return nil
}

func checkDescription(field, s string) *apiError {
	if n := utf8.RuneCountInString(s); n < 1 || n > maxCommandDescription {
		return invalidForm(field, "Must be between 1 and %d in length. It is %d.", maxCommandDescription, n)
	}
	return nil
}

func checkCommands(cmds []Command) *apiError {
	if len(cmds) > maxCommands {
		return invalidForm("commands", "Maximum number of application commands reached (%d)", maxCommands)
	}
	seen := map[string]bool{}
	for i, c := range cmds {
		at := fmt.Sprintf("[%d]", i)
		if c.Type != commandChatInput {
			return invalidForm(at+".type", "this world only knows slash commands (type 1), not type %d", c.Type)
		}
		if seen[c.Name] {
			return invalidForm(at+".name", "Application command names must be unique. %q is repeated.", c.Name)
		}
		seen[c.Name] = true
		if p := c.DefaultMemberPermissions; p != nil {
			if _, err := strconv.ParseUint(*p, 10, 63); err != nil {
				return invalidForm(at+".default_member_permissions", "%q is not a permission bit set", *p)
			}
		}
		if err := firstError(checkName(at+".name", c.Name), checkDescription(at+".description", c.Description), checkOptions(at, 0, c.Options)); err != nil {
			return err
		}
	}
	return nil
}

// checkOptions checks the options of a command, or those nested in one of its
// options, whose type is parent (0 for a command). Subcommands may stand in a command and in a group, and groups only
// in a command. Nothing else holds options.
func checkOptions(at string, parent int, opts []CommandOption) *apiError {
	if len(opts) > maxOptions {
		return invalidForm(at+".options", "Must be %d or fewer in length. It is %d.", maxOptions, len(opts))
	}
	if parent > optionGroup && len(opts) > 0 {
		return invalidForm(at+".options", "Only commands, subcommands and groups have options")
	}
	seen := map[string]bool{}
	optional := false
	for i, o := range opts {
		field := fmt.Sprintf("%s.options[%d]", at, i)
		switch {
		case o.Type < 1 || o.Type > optionLastType:
			return invalidForm(field+".type", "%d is not an option type", o.Type)
		case isSubcommand(o.Type) != isSubcommand(opts[0].Type):
			return invalidForm(field+".type", "Sub-command and sub-command group option types are mutually exclusive to other options")
		case o.Type == optionGroup && parent != 0, o.Type == optionSubcommand && parent == optionSubcommand, parent == optionGroup && o.Type != optionSubcommand:
			return invalidForm(field+".type", "%d is not allowed at this level", o.Type)
		case o.ChannelTypes != nil && o.Type != optionChannel:
			return invalidForm(field+".channel_types", "is for channel options")
		case seen[o.Name]:
			return invalidForm(field+".name", "Option names must be unique. %q is repeated.", o.Name)
		case o.Required && optional:
			return invalidForm(field, "Required options must be placed before non-required options")
		case len(o.Choices) > maxChoices:
			return invalidForm(field+".choices", "Must be %d or fewer in length. It is %d.", maxChoices, len(o.Choices))
		case (o.MinLength != nil || o.MaxLength != nil) && o.Type != optionString:
			return invalidForm(field, "min_length and max_length are for string options")
		case o.MinLength != nil && (*o.MinLength < 0 || *o.MinLength > maxOptionLength):
			return invalidForm(field+".min_length", "Must be between 0 and %d", maxOptionLength)
		case o.MaxLength != nil && (*o.MaxLength < 1 || *o.MaxLength > maxOptionLength):
			return invalidForm(field+".max_length", "Must be between 1 and %d", maxOptionLength)
		}
		for j, c := range o.Choices {
			value, _ := c.Value.(string) // numbers have no length limit
			at := fmt.Sprintf("%s.choices[%d]", field, j)
			if err := firstError(tooLong(at+".name", c.Name, maxChoiceLength), tooLong(at+".value", value, maxChoiceLength)); err != nil {
				return err
			}
		}
		seen[o.Name] = true
		optional = optional || !o.Required
		if err := firstError(checkName(field+".name", o.Name), checkDescription(field+".description", o.Description), checkOptions(field, o.Type, o.Options)); err != nil {
			return err
		}
	}
	return nil
}
