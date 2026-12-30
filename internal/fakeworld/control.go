package fakeworld

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// controlHandler is the API the driver uses. The bot cannot tell it exists.
func (w *World) controlHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, http.StatusOK, w.snapshot())
	})
	mux.HandleFunc("GET /messages", func(rw http.ResponseWriter, _ *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		writeJSON(rw, http.StatusOK, w.messages)
	})
	mux.HandleFunc("GET /attachments/{id}", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		data, ok := w.files[r.PathValue("id")]
		w.mu.Unlock()
		if !ok {
			refuse(rw, http.StatusNotFound, errors.New("no such attachment"))
			return
		}
		_, _ = rw.Write(data) // the driver hung up; it will notice
	})
	mux.HandleFunc("POST /interactions", func(rw http.ResponseWriter, r *http.Request) {
		var in slashRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			refuse(rw, http.StatusBadRequest, err)
			return
		}
		id, err := w.sendSlash(in)
		if err != nil {
			refuse(rw, http.StatusConflict, err)
			return
		}
		writeJSON(rw, http.StatusOK, id)
	})
	mux.HandleFunc("GET /interactions/{id}", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, it := range w.interactions {
			if it.ID == r.PathValue("id") {
				writeJSON(rw, http.StatusOK, it)
				return
			}
		}
		refuse(rw, http.StatusNotFound, errors.New("no such interaction"))
	})
	mux.HandleFunc("PUT /faults/{name}", func(rw http.ResponseWriter, r *http.Request) {
		on, err := strconv.ParseBool(r.URL.Query().Get("on"))
		if err == nil {
			err = w.setFault(Fault(r.PathValue("name")), on)
		}
		if err != nil {
			refuse(rw, http.StatusBadRequest, err)
			return
		}
		rw.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /channels/{name}", func(rw http.ResponseWriter, r *http.Request) {
		if err := w.deleteChannel(r.PathValue("name")); err != nil {
			refuse(rw, http.StatusConflict, err)
			return
		}
		rw.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /bot/healthz", w.botHealth)
	return mux
}

func refuse(rw http.ResponseWriter, status int, err error) {
	http.Error(rw, err.Error(), status)
}

// Health is what the bot's health endpoint answered.
type Health struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// botHealth asks the bot for its health. The host cannot, because the bot sits
// on a sealed network.
func (w *World) botHealth(rw http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.cfg.BotHealthz, nil)
	if err != nil {
		refuse(rw, http.StatusInternalServerError, err)
		return
	}
	resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		refuse(rw, http.StatusBadGateway, err)
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		refuse(rw, http.StatusBadGateway, err)
		return
	}
	writeJSON(rw, http.StatusOK, Health{resp.StatusCode, strings.TrimSpace(string(body))})
}

type slashRequest struct {
	User    string            `json:"user"`
	Command string            `json:"command"`
	Options map[string]string `json:"options"`
}

// sendSlash checks the command the way the Discord app does before it lets a
// member press Enter, then sends it to the bot. It returns the interaction ID.
func (w *World) sendSlash(in slashRequest) (string, error) {
	if _, err := strconv.ParseUint(in.User, 10, 64); err != nil {
		return "", fmt.Errorf("%q is not a Discord user ID (a number)", in.User)
	}
	typed := strings.Fields(in.Command)
	if len(typed) == 0 {
		return "", errors.New("no command")
	}
	w.mu.Lock()
	cmds, s, channels := w.commands[guildID], w.online, slices.Clone(w.channels)
	w.mu.Unlock()

	i := slices.IndexFunc(cmds, func(c Command) bool { return c.Name == typed[0] })
	if i < 0 {
		var names []string
		for _, c := range cmds {
			names = append(names, "/"+c.Name)
		}
		return "", fmt.Errorf("the server has no command /%s; it has %s", typed[0], strings.Join(names, ", "))
	}
	if err := offered(cmds[i], in.User); err != nil {
		return "", err
	}
	filled, err := fillCommand(cmds[i], typed, in.Options, channels)
	if err != nil {
		return "", err
	}
	if s == nil {
		return "", errors.New("the bot is offline, so a member cannot use its commands")
	}

	w.mu.Lock()
	it := &Interaction{ID: w.nextIDLocked(), User: in.User, Command: strings.Join(typed, " "), Options: filled.options, SentAt: time.Now(), Messages: []*Message{}}
	it.token = "interaction-token-" + it.ID
	w.interactions = append(w.interactions, it)
	w.mu.Unlock()
	time.AfterFunc(ackWindow, func() { w.expire(it) })

	permissions := strconv.FormatInt(permissionsOf(in.User), 10)
	resolved := map[string]any{}
	for _, c := range filled.channels {
		resolved[c.ID] = map[string]any{"id": c.ID, "name": c.Name, "type": channelText, "permissions": permissions}
	}

	err = w.dispatch(s, "INTERACTION_CREATE", map[string]any{
		"id": it.ID, "application_id": applicationID, "type": 2, "token": it.token, "version": 1,
		"guild_id": guildID, "channel_id": w.cfg.ChannelID, "locale": "en-US", "guild_locale": "en-US", "app_permissions": strconv.Itoa(everyone),
		"data": map[string]any{"id": cmds[i].ID, "name": typed[0], "type": commandChatInput, "options": filled.options,
			"resolved": map[string]any{"channels": resolved}},
		"member": map[string]any{
			"user":  map[string]any{"id": in.User, "username": "member-" + in.User, "discriminator": "0"},
			"roles": []any{}, "permissions": permissions, "joined_at": "2024-01-01T00:00:00Z", "deaf": false, "mute": false,
		},
	})
	return it.ID, err
}

// expire is what happens three seconds after a member used a command.
func (w *World) expire(it *Interaction) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if it.AckedAt == nil {
		it.Expired = true
		w.violateLocked(discordHost, "/%s was not acknowledged within %s, so the member saw \"The application did not respond\"", it.Command, ackWindow)
	}
}

func fillOptions(command string, opts []CommandOption, given map[string]string, channels []Channel) (chosen, error) {
	out := chosen{options: []Option{}}
	for _, o := range opts {
		v, ok := given[o.Name]
		if !ok {
			if o.Required {
				return out, fmt.Errorf("/%s needs %s=<value> (%s)", command, o.Name, o.Description)
			}
			continue
		}
		var value any = v
		switch {
		case o.Type == optionChannel:
			ch, err := fillChannel(o, v, channels)
			if err != nil {
				return out, err
			}
			value = ch.ID
			out.channels = append(out.channels, ch)
		case o.Type != optionString:
			return out, fmt.Errorf("option %s has type %d, and this world only knows how to fill in text (%d) and channels (%d)", o.Name, o.Type, optionString, optionChannel)
		case len(o.Choices) > 0:
			var err error
			if value, err = fillChoice(o, v); err != nil {
				return out, err
			}
		}
		if n := utf8.RuneCountInString(v); (o.MaxLength != nil && n > *o.MaxLength) || (o.MinLength != nil && n < *o.MinLength) {
			return out, fmt.Errorf("the Discord app does not accept %d characters for %s", n, o.Name)
		}
		out.options = append(out.options, Option{Name: o.Name, Type: o.Type, Value: value})
	}
	if len(out.options) != len(given) {
		return out, fmt.Errorf("/%s does not have all of the options you gave: %v", command, given)
	}
	return out, nil
}

// Client drives a World through its control API.
type Client struct {
	base string
	http *http.Client
}

// NewClient returns a client for the control API at addr (host:port).
func NewClient(addr string) *Client {
	return &Client{base: "http://" + addr, http: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{}}}
}

// State returns the state of the world.
func (c *Client) State(ctx context.Context) (Snapshot, error) {
	return ask[Snapshot](ctx, c, http.MethodGet, "/state", nil)
}

// Messages returns everything the bot said in the server, oldest first.
func (c *Client) Messages(ctx context.Context) ([]Message, error) {
	return ask[[]Message](ctx, c, http.MethodGet, "/messages", nil)
}

// Attachment returns the bytes of an attachment.
func (c *Client) Attachment(ctx context.Context, id string) ([]byte, error) {
	return c.do(ctx, http.MethodGet, "/attachments/"+url.PathEscape(id), nil)
}

// Slash uses a slash command as user, and returns the interaction's ID. A
// subcommand follows the command after a space. Options are given the way a
// member picks them: a choice by its label, and a channel by its name.
func (c *Client) Slash(ctx context.Context, user, command string, options map[string]string) (string, error) {
	return ask[string](ctx, c, http.MethodPost, "/interactions", slashRequest{user, command, options})
}

// Interaction returns a slash command's progress.
func (c *Client) Interaction(ctx context.Context, id string) (Interaction, error) {
	return ask[Interaction](ctx, c, http.MethodGet, "/interactions/"+url.PathEscape(id), nil)
}

// SetFault turns a fault on or off.
func (c *Client) SetFault(ctx context.Context, f Fault, on bool) error {
	_, err := c.do(ctx, http.MethodPut, "/faults/"+url.PathEscape(string(f))+"?on="+strconv.FormatBool(on), nil)
	return err
}

// DeleteChannel deletes a channel of the server, by name.
func (c *Client) DeleteChannel(ctx context.Context, name string) error {
	_, err := c.do(ctx, http.MethodDelete, "/channels/"+url.PathEscape(name), nil)
	return err
}

// BotHealth asks the bot's health endpoint.
func (c *Client) BotHealth(ctx context.Context) (Health, error) {
	return ask[Health](ctx, c, http.MethodGet, "/bot/healthz", nil)
}

func ask[T any](ctx context.Context, c *Client, method, path string, in any) (T, error) {
	var out T
	raw, err := c.do(ctx, method, path, in)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

func (c *Client) do(ctx context.Context, method, path string, in any) ([]byte, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("asking the world: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("asking the world: %w", err)
	}
	if resp.StatusCode >= 300 {
		return nil, errors.New(strings.TrimSpace(string(raw)))
	}
	return raw, nil
}
