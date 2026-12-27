package fakeworld

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The listening services in this world.
const (
	ServiceListenBrainz = "listenbrainz"
	ServiceLastFM       = "lastfm"
)

// Listener is an account on a listening service.
type Listener struct {
	Service string
	Name    string // the canonical spelling; lookups ignore case
	About   string
	Tracks  []Track
	Gap     time.Duration // between two plays
	Failing bool          // the account exists, but reading its history answers 503
}

// Track is something a Listener played in the last six days.
type Track struct {
	Name, Artist string
	Plays        int
}

// hostile names contain Discord markdown. Unescaped, they break the digest.
var hostile = []Track{
	{Name: "Tearin' Up My Heart", Artist: "*NSYNC", Plays: 5},
	{Name: "`Backtick` Blues", Artist: "snake_case ~ [crew]", Plays: 3},
	{Name: "Plain Song", Artist: "The Regulars", Plays: 1},
}

// Listeners is every account that exists. Any other name is unknown to both
// services.
var Listeners = []Listener{
	{Service: ServiceListenBrainz, Name: "busy_bea", About: "9 plays this week, with markdown in the names", Tracks: hostile, Gap: 17 * time.Hour},
	{Service: ServiceListenBrainz, Name: "quiet_quinn", About: "nothing this week, one play 30 days ago"},
	{Service: ServiceListenBrainz, Name: "failing_fay", About: "can be linked, but reading its history always fails", Failing: true},
	{Service: ServiceLastFM, Name: "BusyBob", About: "9 plays this week, with markdown in the names, and a track playing now", Tracks: hostile, Gap: 11 * time.Hour},
	{Service: ServiceLastFM, Name: "QuietKim", About: "nothing this week, one play 30 days ago"},
	{Service: ServiceLastFM, Name: "FailingFred", About: "can be linked, but reading its history always fails", Failing: true},
}

type play struct {
	at           int64
	name, artist string
}

// plays returns l's history, newest first: one play every Gap, ending in the
// last hour, and one old play that no weekly digest may count.
func (l Listener) plays(now time.Time) []play {
	at := now.Truncate(time.Hour)
	var out []play
	for _, t := range l.Tracks {
		for range t.Plays {
			out = append(out, play{at.Unix(), t.Name, t.Artist})
			at = at.Add(-l.Gap)
		}
	}
	return append(out, play{now.Add(-30 * 24 * time.Hour).Unix(), "Old Song", "Last Month"})
}

func findListener(service, name string) (Listener, bool) {
	i := slices.IndexFunc(Listeners, func(l Listener) bool {
		return l.Service == service && strings.EqualFold(l.Name, name)
	})
	if i < 0 {
		return Listener{}, false
	}
	return Listeners[i], true
}

func (w *World) listenBrainzHandler() http.Handler {
	mux := http.NewServeMux()
	find := func(rw http.ResponseWriter, r *http.Request) (Listener, bool) {
		l, ok := findListener(ServiceListenBrainz, r.PathValue("user"))
		if !ok {
			writeJSON(rw, http.StatusNotFound, map[string]any{"code": 404, "error": "Cannot find user: " + r.PathValue("user")})
		}
		return l, ok
	}
	mux.HandleFunc("GET /1/user/{user}/listen-count", func(rw http.ResponseWriter, r *http.Request) {
		if l, ok := find(rw, r); ok {
			writeJSON(rw, http.StatusOK, map[string]any{"payload": map[string]any{"count": len(l.plays(time.Now()))}})
		}
	})
	mux.HandleFunc("GET /1/user/{user}/listens", func(rw http.ResponseWriter, r *http.Request) {
		l, ok := find(rw, r)
		if !ok {
			return
		}
		if l.Failing {
			writeJSON(rw, http.StatusServiceUnavailable, map[string]any{"code": 503, "error": "The listens database is momentarily offline."})
			return
		}
		after, before, count := int64Query(r, "min_ts", 0), int64Query(r, "max_ts", 1<<62), int64Query(r, "count", 25)
		if count < 1 || count > 1000 || after >= before {
			w.violate(listenBrainzHost, "listens with min_ts=%d max_ts=%d count=%d", after, before, count)
			writeJSON(rw, http.StatusBadRequest, map[string]any{"code": 400, "error": "Invalid parameters"})
			return
		}
		out := []any{}
		for _, p := range l.plays(time.Now()) {
			if p.at > after && p.at < before && int64(len(out)) < count {
				out = append(out, map[string]any{"listened_at": p.at, "user_name": l.Name,
					"track_metadata": map[string]any{"track_name": p.name, "artist_name": p.artist}})
			}
		}
		writeJSON(rw, http.StatusOK, map[string]any{"payload": map[string]any{"count": len(out), "user_id": l.Name, "listens": out}})
	})
	mux.HandleFunc("/", w.noSuchRoute)
	return mux
}

// serveLastFM answers Last.fm's single endpoint, which picks the method from
// the query and spells every number as a string.
func (w *World) serveLastFM(rw http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	fail := func(status, code int, message string) {
		writeJSON(rw, status, map[string]any{"error": code, "message": message})
	}
	if r.Method != http.MethodGet || r.URL.Path != "/2.0/" {
		w.noSuchRoute(rw, r)
		return
	}
	if q.Get("api_key") != w.cfg.LastFMKey {
		w.violate(lastFMHost, "wrong API key")
		fail(http.StatusForbidden, 10, "Invalid API key - You must be granted a valid key by last.fm")
		return
	}
	l, ok := findListener(ServiceLastFM, q.Get("user"))
	if !ok {
		fail(http.StatusNotFound, 6, "User not found")
		return
	}
	switch method := q.Get("method"); strings.ToLower(method) {
	case "user.getinfo":
		writeJSON(rw, http.StatusOK, map[string]any{"user": map[string]any{"name": l.Name, "playcount": strconv.Itoa(len(l.plays(time.Now())))}})
	case "user.getrecenttracks":
		if l.Failing {
			fail(http.StatusServiceUnavailable, 8, "Operation failed - Most likely the backend service failed. Please try again.")
			return
		}
		w.recentTracks(rw, r, l)
	default:
		w.violate(lastFMHost, "unknown method %q", method)
		fail(http.StatusBadRequest, 3, "Invalid Method - No method with that name in this package")
	}
}

func (w *World) recentTracks(rw http.ResponseWriter, r *http.Request, l Listener) {
	from, to := int64Query(r, "from", 0), int64Query(r, "to", 1<<62)
	limit, page := int64Query(r, "limit", 50), int64Query(r, "page", 1)
	if limit < 1 || limit > 200 || page < 1 {
		w.violate(lastFMHost, "getRecentTracks with limit=%d page=%d", limit, page)
		writeJSON(rw, http.StatusBadRequest, map[string]any{"error": 6, "message": "Invalid parameters"})
		return
	}
	var in []play
	for _, p := range l.plays(time.Now()) {
		if p.at >= from && p.at <= to {
			in = append(in, p)
		}
	}
	total := int64(len(in))
	pages := (total + limit - 1) / limit
	tracks := []any{}
	if len(l.Tracks) > 0 { // the track playing now has no date and leads every page
		tracks = append(tracks, map[string]any{"name": "Playing Now", "artist": map[string]any{"#text": "Nobody Counts Me"},
			"@attr": map[string]any{"nowplaying": "true"}})
	}
	for _, p := range in[min((page-1)*limit, total):min(page*limit, total)] {
		tracks = append(tracks, map[string]any{"name": p.name, "artist": map[string]any{"#text": p.artist},
			"date": map[string]any{"uts": strconv.FormatInt(p.at, 10)}})
	}
	writeJSON(rw, http.StatusOK, map[string]any{"recenttracks": map[string]any{
		"track": tracks,
		"@attr": map[string]any{"user": l.Name, "page": strconv.FormatInt(page, 10), "perPage": strconv.FormatInt(limit, 10),
			"totalPages": strconv.FormatInt(pages, 10), "total": strconv.FormatInt(total, 10)},
	}})
}

func (w *World) noSuchRoute(rw http.ResponseWriter, r *http.Request) {
	w.violate(r.Host, "%s %s is not a route this world knows. If the bot should call it, teach internal/fakeworld about it", r.Method, r.URL.Path)
	writeJSON(rw, http.StatusNotFound, map[string]any{"message": "404: Not Found", "code": 0})
}

// int64Query reads a number, and -1 for something that is not one.
func int64Query(r *http.Request, key string, fallback int64) int64 {
	s := r.URL.Query().Get(key)
	if s == "" {
		return fallback
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return -1
	}
	return n
}

func writeJSON(rw http.ResponseWriter, status int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(v) // the client hung up; it will notice
}
