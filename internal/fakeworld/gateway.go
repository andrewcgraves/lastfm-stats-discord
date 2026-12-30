package fakeworld

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Gateway opcodes and close codes.
// https://discord.com/developers/docs/topics/opcodes-and-status-codes#gateway
const (
	opDispatch       = 0
	opHeartbeat      = 1
	opIdentify       = 2
	opPresence       = 3
	opResume         = 6
	opInvalidSession = 9
	opHello          = 10
	opHeartbeatAck   = 11

	closeUnknownOpcode     = 4001
	closeDecodeError       = 4002
	closeNotAuthenticated  = 4003
	closeAuthFailed        = 4004
	closeAlreadyIdentified = 4005
	closeDisallowedIntents = 4014

	intentGuilds = 1 << 0
	// Members, presences and message content need Discord's approval.
	privilegedIntents = 1<<1 | 1<<8 | 1<<15

	// Discord sends about 41 s. A short run should see more than one beat.
	heartbeatInterval = 5 * time.Second
)

// session outlives its connection, so the bot can resume it.
type session struct {
	id   string
	seq  int64
	conn *gatewayConn // nil while disconnected
}

type gatewayConn struct {
	ws *websocket.Conn
	mu sync.Mutex // gorilla allows one writer at a time
}

type frame struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d"`
}

func (c *gatewayConn) send(v any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ws.WriteJSON(v)
}

func (c *gatewayConn) sendOp(op int, d any) error {
	return c.send(map[string]any{"op": op, "d": d})
}

// closed is why the world ends a connection.
type closed struct {
	code   int
	reason string
}

func (c *closed) Error() string { return c.reason }

func (w *World) serveGateway(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	down := w.faults[FaultGateway]
	w.mu.Unlock()
	if down {
		http.Error(rw, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	if q := r.URL.Query(); q.Get("encoding") != "json" || (q.Get("v") != "9" && q.Get("v") != "10") {
		w.violate(gatewayHost, "connected with %q; want v=9 or v=10, and encoding=json", r.URL.RawQuery)
		http.Error(rw, "bad gateway version or encoding", http.StatusBadRequest)
		return
	}
	ws, err := (&websocket.Upgrader{}).Upgrade(rw, r, nil)
	if err != nil {
		return // Upgrade has answered
	}
	defer func() { _ = ws.Close() }() // the connection is over either way
	conn := &gatewayConn{ws: ws}
	err = w.converse(conn)
	w.disconnect(conn, err)
	var c *closed
	if errors.As(err, &c) {
		w.violate(gatewayHost, "closed with %d: %s", c.code, c.reason)
		msg := websocket.FormatCloseMessage(c.code, c.reason)
		_ = ws.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second)) // the bot may be gone
	}
	w.note(gatewayHost, "disconnected: "+err.Error(), 0)
}

// converse speaks the gateway protocol until the connection ends.
func (w *World) converse(conn *gatewayConn) error {
	if err := conn.sendOp(opHello, map[string]any{"heartbeat_interval": heartbeatInterval.Milliseconds()}); err != nil {
		return err
	}
	identified := false
	for {
		_, raw, err := conn.ws.ReadMessage()
		if err != nil {
			return err
		}
		var f frame
		if err := json.Unmarshal(raw, &f); err != nil {
			return &closed{closeDecodeError, "Decode error: " + err.Error()}
		}
		switch f.Op {
		case opHeartbeat:
			w.mu.Lock()
			w.heartbeats++
			w.mu.Unlock()
			err = conn.sendOp(opHeartbeatAck, nil)
		case opIdentify:
			if identified {
				return &closed{closeAlreadyIdentified, "Already authenticated."}
			}
			identified = true
			err = w.identify(conn, f.D)
		case opResume:
			identified, err = w.resume(conn, f.D)
		case opPresence:
			if !identified {
				return &closed{closeNotAuthenticated, "Not authenticated."}
			}
			err = w.setPresence(f.D)
		default:
			return &closed{closeUnknownOpcode, "Unknown opcode."}
		}
		if err != nil {
			return err
		}
	}
}

func (w *World) identify(conn *gatewayConn, raw json.RawMessage) error {
	var d struct {
		Token      string         `json:"token"`
		Intents    int            `json:"intents"`
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(raw, &d); err != nil || d.Properties == nil {
		return &closed{closeDecodeError, "Identify needs a token, intents and properties."}
	}
	if d.Token != "Bot "+w.cfg.Token && d.Token != w.cfg.Token {
		return &closed{closeAuthFailed, "Authentication failed."}
	}
	if d.Intents&privilegedIntents != 0 {
		return &closed{closeDisallowedIntents, "Disallowed intent(s)."}
	}
	w.mu.Lock()
	s := &session{id: "session-" + w.nextIDLocked(), conn: conn}
	w.sessions[s.id] = s
	w.identifies++
	w.mu.Unlock()
	w.note(gatewayHost, "IDENTIFY", 0)

	err := w.dispatch(s, "READY", map[string]any{
		"v": 9, "session_id": s.id, "resume_gateway_url": "wss://" + gatewayHost, "user": botUser(),
		"application": map[string]any{"id": applicationID, "flags": 0},
		"guilds":      []any{map[string]any{"id": guildID, "unavailable": true}},
	})
	if err == nil && d.Intents&intentGuilds != 0 {
		err = w.dispatch(s, "GUILD_CREATE", map[string]any{
			"id": guildID, "name": guildName, "unavailable": false, "member_count": 5, "joined_at": time.Now().UTC(),
			"channels": []any{map[string]any{"id": w.cfg.ChannelID, "type": 0, "name": "music"}},
			"roles":    []any{}, "emojis": []any{}, "members": []any{}, "presences": []any{}, "voice_states": []any{}, "threads": []any{},
		})
	}
	if err != nil {
		return err
	}
	w.setOnline(s)
	return nil
}

// resume continues a known session. Nothing is replayed, because the world
// refuses interactions while the bot is offline. An unknown session is
// answered with Invalid Session, and the bot must identify again.
func (w *World) resume(conn *gatewayConn, raw json.RawMessage) (resumed bool, err error) {
	var d struct {
		Token     string `json:"token"`
		SessionID string `json:"session_id"`
		Seq       int64  `json:"seq"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return false, &closed{closeDecodeError, "Decode error: " + err.Error()}
	}
	if d.Token != "Bot "+w.cfg.Token && d.Token != w.cfg.Token {
		return false, &closed{closeAuthFailed, "Authentication failed."}
	}
	w.mu.Lock()
	s, ok := w.sessions[d.SessionID]
	ok = ok && d.Seq <= s.seq
	if ok {
		s.conn = conn
		w.resumes++
	}
	w.mu.Unlock()
	if !ok {
		w.note(gatewayHost, "RESUME of an unknown session", 0)
		return false, conn.sendOp(opInvalidSession, false)
	}
	w.note(gatewayHost, "RESUME", 0)
	if err := w.dispatch(s, "RESUMED", map[string]any{}); err != nil {
		return true, err
	}
	w.setOnline(s)
	return true, nil
}

func (w *World) setPresence(raw json.RawMessage) error {
	var d struct {
		Status     string `json:"status"`
		Activities []struct {
			Name string `json:"name"`
			Type int    `json:"type"`
		} `json:"activities"`
	}
	if err := json.Unmarshal(raw, &d); err != nil || d.Activities == nil || d.Status == "" {
		return &closed{closeDecodeError, "Presence needs a status and a list of activities."}
	}
	text := d.Status
	for _, a := range d.Activities {
		if a.Name == "" {
			return &closed{closeDecodeError, "An activity needs a name."}
		}
		verb := map[int]string{0: "Playing", 1: "Streaming", 2: "Listening to", 3: "Watching", 5: "Competing in"}[a.Type]
		text += ", " + verb + " " + a.Name
	}
	w.mu.Lock()
	w.presence = text
	w.mu.Unlock()
	return nil
}

// dispatch sends an event to s.
func (w *World) dispatch(s *session, event string, d any) error {
	w.mu.Lock()
	s.seq++
	seq, conn := s.seq, s.conn
	w.mu.Unlock()
	if conn == nil {
		return errors.New("the session is not connected")
	}
	return conn.send(map[string]any{"op": opDispatch, "t": event, "s": seq, "d": d})
}

func (w *World) setOnline(s *session) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.online = s
}

// disconnect forgets conn. A clean close ends the session; anything else
// leaves it open to a resume.
func (w *World) disconnect(conn *gatewayConn, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, s := range w.sessions {
		if s.conn != conn {
			continue
		}
		s.conn = nil
		if w.online == s {
			w.online = nil
		}
		if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
			delete(w.sessions, id)
		}
	}
}

// dropGateway cuts every gateway connection without a close frame.
func (w *World) dropGateway() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, s := range w.sessions {
		if s.conn != nil {
			_ = s.conn.ws.Close()
		}
	}
}
