package fakeworld

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ackWindow     = 3 * time.Second
	tokenLifetime = 15 * time.Minute
)

// How a Message came to be.
const (
	KindPost     = "post"      // sent to a channel by the bot on its own
	KindReply    = "reply"     // the reply to a slash command
	KindFollowUp = "follow-up" // sent after the reply to a slash command
)

// Message is something the bot said in the server.
type Message struct {
	ID          string       `json:"id"`
	Kind        string       `json:"kind"`
	ChannelID   string       `json:"channel_id"`
	Channel     string       `json:"channel"` // its name
	At          time.Time    `json:"at"`
	Content     string       `json:"content"`
	Embeds      []Embed      `json:"embeds"`
	Attachments []Attachment `json:"attachments"`
	Ephemeral   bool         `json:"ephemeral,omitempty"`  // only the member who ran the command sees it
	Thinking    bool         `json:"thinking,omitempty"`   // acknowledged, with no content yet
	ReplyLost   bool         `json:"reply_lost,omitempty"` // stored, but the bot was never told
}

// Attachment is a file in a Message.
type Attachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
	URL         string `json:"url"`
}

// Interaction is one use of a slash command.
type Interaction struct {
	ID       string     `json:"id"`
	User     string     `json:"user"`
	Command  string     `json:"command"`
	Options  []Option   `json:"options"`
	SentAt   time.Time  `json:"sent_at"`
	AckedAt  *time.Time `json:"acked_at"`
	Expired  bool       `json:"expired"` // not acknowledged in time, so the member saw an error
	Messages []*Message `json:"messages"`

	token string
}

// Option is a value a member gave to a slash command.
type Option struct {
	Name    string   `json:"name"`
	Type    int      `json:"type"`
	Value   any      `json:"value,omitempty"`
	Options []Option `json:"options,omitempty"` // those of a subcommand
}

const flagEphemeral = 1 << 6

// messagePayload is the body of every call that sends or edits a message.
// Pointers tell a missing field from an empty one, which matters for edits.
type messagePayload struct {
	Content *string  `json:"content"`
	Embeds  *[]Embed `json:"embeds"`
	Flags   int      `json:"flags"`
}

type upload struct {
	name, contentType string
	data              []byte
}

// discordHandler is the REST API. discordgo uses v9; v10 has the same routes.
func (w *World) discordHandler() http.Handler {
	mux := http.NewServeMux()
	route := func(pattern string, needsToken bool, h func(*http.Request) (any, *apiError)) {
		method, path, _ := strings.Cut(pattern, " ")
		handler := w.discordRoute(needsToken, h)
		mux.HandleFunc(method+" /api/v9"+path, handler)
		mux.HandleFunc(method+" /api/v10"+path, handler)
	}
	route("GET /users/@me", true, func(*http.Request) (any, *apiError) { return botUser(), nil })
	route("GET /gateway", false, func(*http.Request) (any, *apiError) {
		return map[string]string{"url": "wss://" + gatewayHost}, nil
	})
	route("GET /applications/@me", true, w.getApplication)
	route("PATCH /applications/@me", true, w.editApplication)
	route("PUT /applications/{app}/commands", true, w.overwriteCommands)
	route("PUT /applications/{app}/guilds/{guild}/commands", true, w.overwriteCommands)
	route("POST /interactions/{id}/{token}/callback", false, w.acknowledge)
	route("PATCH /webhooks/{app}/{token}/messages/@original", false, w.editOriginal)
	route("POST /webhooks/{app}/{token}", false, w.followUp)
	route("POST /channels/{channel}/messages", true, w.postMessage)
	mux.HandleFunc("/", w.noSuchRoute)
	return mux
}

func botUser() map[string]any {
	return map[string]any{"id": applicationID, "username": "verify-bot", "discriminator": "0", "bot": true}
}

// noContent makes discordRoute answer 204.
type noContent struct{}

// discordRoute checks the token, runs h, and answers in Discord's shape. Every
// refusal the bot could have avoided is a violation.
func (w *World) discordRoute(needsToken bool, h func(*http.Request) (any, *apiError)) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		var body any
		var err *apiError
		if needsToken && r.Header.Get("Authorization") != "Bot "+w.cfg.Token {
			err = &apiError{status: http.StatusUnauthorized, code: 0, message: "401: Unauthorized"}
		} else {
			body, err = h(r)
		}
		if err != nil {
			if !err.blameless {
				w.violate(discordHost, "%s %s: %v", r.Method, r.URL.Path, err)
			}
			writeJSON(rw, err.status, map[string]any{"message": err.message, "code": err.code})
			return
		}
		if m, ok := body.(Message); ok && m.ReplyLost {
			dropConnection(rw)
			return
		}
		if _, ok := body.(noContent); ok {
			rw.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(rw, http.StatusOK, body)
	}
}

// dropConnection hangs up without a response, like a network failure.
func dropConnection(rw http.ResponseWriter) {
	conn, _, err := http.NewResponseController(rw).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

func (w *World) getApplication(*http.Request) (any, *apiError) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return map[string]string{"id": applicationID, "name": "verify-bot", "description": w.aboutMe}, nil
}

func (w *World) editApplication(r *http.Request) (any, *apiError) {
	var in struct {
		Description *string `json:"description"`
	}
	if _, err := readBody(r, &in); err != nil {
		return nil, err
	}
	if in.Description != nil {
		if err := tooLong("description", *in.Description, maxAboutMe); err != nil {
			return nil, err
		}
		w.mu.Lock()
		w.aboutMe = *in.Description
		w.mu.Unlock()
	}
	return w.getApplication(r)
}

// overwriteCommands replaces the global commands, or those of one guild.
func (w *World) overwriteCommands(r *http.Request) (any, *apiError) {
	if r.PathValue("app") != applicationID {
		return nil, &apiError{status: http.StatusNotFound, code: 10002, message: "Unknown Application"}
	}
	guild := r.PathValue("guild")
	if guild != "" && guild != guildID {
		return nil, &apiError{status: http.StatusForbidden, code: 50001, message: "Missing Access"}
	}
	var cmds []Command
	if _, err := readBody(r, &cmds); err != nil {
		return nil, err
	}
	for i := range cmds {
		if cmds[i].Type == 0 {
			cmds[i].Type = commandChatInput
		}
	}
	if err := checkCommands(cmds); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range cmds {
		cmds[i].ID = w.nextIDLocked()
	}
	w.commands[guild] = cmds
	return cmds, nil
}

// acknowledge is the bot's first response to an interaction.
func (w *World) acknowledge(r *http.Request) (any, *apiError) {
	var in struct {
		Type int            `json:"type"`
		Data messagePayload `json:"data"`
	}
	files, err := readBody(r, &in)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	it := w.interactionLocked(r.PathValue("token"))
	if it == nil || it.ID != r.PathValue("id") || it.Expired {
		return nil, &apiError{status: http.StatusNotFound, code: 10062, message: "Unknown interaction"}
	}
	if it.AckedAt != nil {
		return nil, &apiError{status: http.StatusBadRequest, code: 40060, message: "Interaction has already been acknowledged."}
	}
	m := &Message{Kind: KindReply, ChannelID: w.cfg.ChannelID, Channel: commandChannel, Ephemeral: in.Data.Flags&flagEphemeral != 0}
	switch in.Type {
	case 4: // reply now
		if err := w.applyLocked(m, in.Data, files); err != nil {
			return nil, err
		}
	case 5: // reply later; the member sees "thinking..."
		m.Thinking = true
	default:
		return nil, invalidForm("type", "%d is not a valid response to a slash command", in.Type)
	}
	now := time.Now()
	it.AckedAt = &now
	w.addLocked(m)
	it.Messages = append(it.Messages, m)
	return noContent{}, nil
}

// editOriginal edits the reply to a slash command.
func (w *World) editOriginal(r *http.Request) (any, *apiError) {
	var in messagePayload
	files, err := readBody(r, &in)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	it, err := w.acknowledgedLocked(r)
	if err != nil {
		return nil, err
	}
	m := it.Messages[0]
	if err := w.applyLocked(m, in, files); err != nil {
		return nil, err
	}
	m.Thinking = false
	return *m, nil
}

func (w *World) followUp(r *http.Request) (any, *apiError) {
	var in messagePayload
	files, err := readBody(r, &in)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	it, err := w.acknowledgedLocked(r)
	if err != nil {
		return nil, err
	}
	m := &Message{Kind: KindFollowUp, ChannelID: w.cfg.ChannelID, Channel: commandChannel, Ephemeral: in.Flags&flagEphemeral != 0}
	if err := w.applyLocked(m, in, files); err != nil {
		return nil, err
	}
	w.addLocked(m)
	it.Messages = append(it.Messages, m)
	if r.URL.Query().Get("wait") != "true" {
		return noContent{}, nil
	}
	return *m, nil
}

func (w *World) postMessage(r *http.Request) (any, *apiError) {
	ch, err := w.postable(r.PathValue("channel"))
	if err != nil {
		return nil, err
	}
	var in messagePayload
	files, err := readBody(r, &in)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	m := &Message{Kind: KindPost, ChannelID: ch.ID, Channel: ch.Name}
	if err := w.applyLocked(m, in, files); err != nil {
		return nil, err
	}
	m.ReplyLost = w.faults[FaultLostReply]
	w.faults[FaultLostReply] = false
	w.addLocked(m)
	return *m, nil
}

func (w *World) interactionLocked(token string) *Interaction {
	for _, it := range w.interactions {
		if it.token == token {
			return it
		}
	}
	return nil
}

// acknowledgedLocked finds the interaction whose reply r edits or follows.
func (w *World) acknowledgedLocked(r *http.Request) (*Interaction, *apiError) {
	it := w.interactionLocked(r.PathValue("token"))
	if r.PathValue("app") != applicationID || it == nil || it.AckedAt == nil {
		return nil, &apiError{status: http.StatusNotFound, code: 10015, message: "Unknown Webhook (the interaction was never acknowledged)"}
	}
	if time.Since(it.SentAt) > tokenLifetime {
		return nil, &apiError{status: http.StatusUnauthorized, code: 50027, message: "Invalid Webhook Token (it lasts 15 minutes)"}
	}
	return it, nil
}

// applyLocked checks in as a change to m, and makes the change if it is valid.
func (w *World) applyLocked(m *Message, in messagePayload, files []upload) *apiError {
	content, embeds := m.Content, m.Embeds
	if in.Content != nil {
		content = *in.Content
	}
	if in.Embeds != nil {
		embeds = *in.Embeds
	}
	uploaded := map[string]bool{}
	for _, a := range m.Attachments {
		uploaded[a.Filename] = true
	}
	size := 0
	for _, f := range files {
		uploaded[f.name] = true
		size += len(f.data)
	}
	if size > maxUpload {
		return &apiError{status: http.StatusRequestEntityTooLarge, code: 40005, message: "Request entity too large"}
	}
	if err := checkMessage(content, embeds, uploaded); err != nil {
		return err
	}
	m.Content, m.Embeds = content, embeds
	for _, f := range files {
		id := w.nextIDLocked()
		w.files[id] = f.data
		m.Attachments = append(m.Attachments, Attachment{ID: id, Filename: f.name, ContentType: f.contentType, Size: len(f.data),
			URL: "https://cdn.discordapp.com/attachments/" + m.ChannelID + "/" + id + "/" + f.name})
	}
	return nil
}

func (w *World) addLocked(m *Message) {
	m.ID, m.At = w.nextIDLocked(), time.Now()
	w.messages = append(w.messages, m)
}

// readBody decodes a JSON body, or a multipart one with its files.
func readBody(r *http.Request, into any) ([]upload, *apiError) {
	contentType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return nil, invalidForm("Content-Type", "%v", err)
	}
	body := http.MaxBytesReader(nil, r.Body, 4*maxUpload)
	switch contentType {
	case "application/json":
		return nil, decode(body, into)
	case "multipart/form-data":
		return readMultipart(multipart.NewReader(body, params["boundary"]), into)
	}
	return nil, invalidForm("Content-Type", "Expected application/json or multipart/form-data, not %q", contentType)
}

func readMultipart(mr *multipart.Reader, into any) ([]upload, *apiError) {
	var files []upload
	payload := false
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, invalidForm("body", "%v", err)
		}
		switch name := part.FormName(); {
		case name == "payload_json":
			payload = true
			if err := decode(part, into); err != nil {
				return nil, err
			}
		case strings.HasPrefix(name, "files[") && part.FileName() != "":
			data, err := io.ReadAll(part)
			if err != nil {
				return nil, invalidForm(name, "%v", err)
			}
			files = append(files, upload{part.FileName(), part.Header.Get("Content-Type"), data})
		default:
			return nil, invalidForm(name, "is not a part this world knows")
		}
	}
	if !payload {
		return nil, invalidForm("payload_json", "This field is required")
	}
	return files, nil
}

func decode(r io.Reader, into any) *apiError {
	raw, err := io.ReadAll(r)
	if err != nil {
		return invalidForm("body", "%v", err)
	}
	if !utf8.Valid(raw) {
		return invalidForm("body", "is not valid UTF-8")
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return &apiError{status: http.StatusBadRequest, code: 50109, message: "The request body contains invalid JSON: " + err.Error()}
	}
	return nil
}
