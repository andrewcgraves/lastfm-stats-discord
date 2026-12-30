package listenbrainz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/tracetest"
)

// newTestClient points a client at handler with rate limiting off and every
// retry sleep recorded instead of waited.
func newTestClient(t *testing.T, token string, handler http.HandlerFunc) (*Client, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := New(token)
	c.baseURL = srv.URL + "/1/"
	c.gap = 0
	var mu sync.Mutex
	var slept []time.Duration
	c.sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		defer mu.Unlock()
		slept = append(slept, d)
		return ctx.Err()
	}
	return c, &slept
}

var (
	windowFrom = time.Unix(1_700_000_000, 0)
	windowTo   = windowFrom.Add(7 * 24 * time.Hour)
)

type apiListen struct {
	ListenedAt    int64 `json:"listened_at"`
	TrackMetadata struct {
		ArtistName string `json:"artist_name"`
		TrackName  string `json:"track_name"`
	} `json:"track_metadata"`
}

func writeListens(t *testing.T, w http.ResponseWriter, ls []apiListen) {
	t.Helper()
	var resp struct {
		Payload struct {
			Count   int         `json:"count"`
			Listens []apiListen `json:"listens"`
		} `json:"payload"`
	}
	resp.Payload.Count = len(ls)
	resp.Payload.Listens = ls
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		t.Error(err)
	}
}

// fakeHistory serves user "alice"'s listens newest first, honouring the
// exclusive min_ts/max_ts bounds and count like the real server.
func fakeHistory(t *testing.T, history []apiListen, queries *[]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/1/user/alice/listens" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		q := r.URL.Query()
		*queries = append(*queries, r.URL.RawQuery)
		minTS, _ := strconv.ParseInt(q.Get("min_ts"), 10, 64)
		maxTS, _ := strconv.ParseInt(q.Get("max_ts"), 10, 64)
		count, _ := strconv.Atoi(q.Get("count"))
		if maxTS <= minTS {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var page []apiListen
		for _, l := range history {
			if l.ListenedAt > minTS && l.ListenedAt < maxTS && len(page) < count {
				page = append(page, l)
			}
		}
		writeListens(t, w, page)
	}
}

func listen(ts int64, track, artist string) apiListen {
	l := apiListen{ListenedAt: ts}
	l.TrackMetadata.TrackName = track
	l.TrackMetadata.ArtistName = artist
	return l
}

func TestListensPagesAcrossThePageSizeBoundary(t *testing.T) {
	// 1500 listens inside the window (newest first), plus one on each side.
	history := []apiListen{listen(windowTo.Unix()+1, "after", "X")}
	for i := range 1500 {
		history = append(history, listen(windowTo.Unix()-int64(i)*60, fmt.Sprintf("t%d", i), "A"))
	}
	history = append(history, listen(windowFrom.Unix()-1, "before", "X"))

	var queries []string
	c, _ := newTestClient(t, "", fakeHistory(t, history, &queries))
	got, err := c.Listens(context.Background(), "alice", windowFrom, windowTo)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1500 {
		t.Fatalf("got %d listens, want 1500", len(got))
	}
	seen := map[string]bool{}
	for _, l := range got {
		if l.At.Before(windowFrom) || l.At.After(windowTo) {
			t.Fatalf("listen %+v is outside the window", l)
		}
		if seen[l.Track] {
			t.Fatalf("listen %q returned twice", l.Track)
		}
		seen[l.Track] = true
	}
	if !seen["t0"] || !seen["t1499"] || got[0].Artist != "A" {
		t.Fatalf("missing the window's edges: first %+v", got[0])
	}
	if len(queries) != 2 {
		t.Fatalf("got %d requests, want 2 (a full page, then a short one): %v", len(queries), queries)
	}
	first, _ := url.ParseQuery(queries[0])
	if first.Get("min_ts") != strconv.FormatInt(windowFrom.Unix()-1, 10) || first.Get("max_ts") != strconv.FormatInt(windowTo.Unix()+1, 10) || first.Get("count") != "1000" {
		t.Errorf("first query = %s", queries[0])
	}
}

func TestListensStopsOnShortPage(t *testing.T) {
	var queries []string
	c, _ := newTestClient(t, "", fakeHistory(t, []apiListen{listen(windowFrom.Unix()+10, "s", "a")}, &queries))
	got, err := c.Listens(context.Background(), "alice", windowFrom, windowTo)
	if err != nil {
		t.Fatal(err)
	}
	want := []listens.Listen{{At: time.Unix(windowFrom.Unix()+10, 0), Track: "s", Artist: "a"}}
	if fmt.Sprint(got) != fmt.Sprint(want) || len(queries) != 1 {
		t.Fatalf("got %+v after %d requests", got, len(queries))
	}
}

func TestUnknownUser(t *testing.T) {
	var calls atomic.Int32
	c, _ := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"code":404,"error":"Cannot find user: nobody"}`)
	})
	_, err := c.Lookup(context.Background(), "nobody")
	if !errors.Is(err, listens.ErrUserNotFound) {
		t.Fatalf("got %v, want ErrUserNotFound", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("a missing user must not be retried, got %d calls", calls.Load())
	}
	if _, err := c.Listens(context.Background(), "nobody", windowFrom, windowTo); !errors.Is(err, listens.ErrUserNotFound) {
		t.Fatalf("Listens: got %v, want ErrUserNotFound", err)
	}
}

func TestLookupReturnsNameAsGiven(t *testing.T) {
	c, _ := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"payload":{"count":42}}`)
	})
	name, err := c.Lookup(context.Background(), "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if name != "Alice" {
		t.Fatalf("got %q, want Alice", name)
	}
}

func TestRateLimitedRetryWaitsForReset(t *testing.T) {
	var calls atomic.Int32
	c, slept := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("X-RateLimit-Reset-In", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"code":429,"error":"Too many requests"}`)
			return
		}
		fmt.Fprint(w, `{"payload":{"count":1}}`)
	})
	if _, err := c.Lookup(context.Background(), "alice"); err != nil {
		t.Fatalf("expected success after the rate limit reset, got %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("got %d calls, want 2", calls.Load())
	}
	if len(*slept) != 1 || (*slept)[0] != 7*time.Second {
		t.Fatalf("waited %v before retrying, want [7s]", *slept)
	}
}

func TestRateLimitWaitIsBounded(t *testing.T) {
	var calls atomic.Int32
	c, slept := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("X-RateLimit-Reset-In", "86400")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `{"payload":{"count":1}}`)
	})
	if _, err := c.Lookup(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	if len(*slept) != 1 || (*slept)[0] != maxRateLimitWait {
		t.Fatalf("waited %v, want [%s]", *slept, maxRateLimitWait)
	}
}

func TestUnusableResetHeaderFallsBackToBackoff(t *testing.T) {
	for _, header := range []string{"", "0", "-3", "soon"} {
		var calls atomic.Int32
		c, slept := newTestClient(t, "", func(w http.ResponseWriter, _ *http.Request) {
			if calls.Add(1) == 1 {
				w.Header().Set("X-RateLimit-Reset-In", header)
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			fmt.Fprint(w, `{"payload":{"count":1}}`)
		})
		if _, err := c.Lookup(context.Background(), "alice"); err != nil {
			t.Fatal(err)
		}
		if len(*slept) != 1 || (*slept)[0] != 2*time.Second {
			t.Errorf("header %q: waited %v, want [2s]", header, *slept)
		}
	}
}

func TestRetriesTransientFailures(t *testing.T) {
	failures := []func(w http.ResponseWriter){
		func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
		func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) },
		func(w http.ResponseWriter) { fmt.Fprint(w, `<html>oops</html>`) },
	}
	var calls atomic.Int32
	c, _ := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		if n <= len(failures) {
			failures[n-1](w)
			return
		}
		fmt.Fprint(w, `{"payload":{"count":1}}`)
	})
	if _, err := c.Lookup(context.Background(), "alice"); err != nil {
		t.Fatalf("expected success after retries, got %v", err)
	}
	if calls.Load() != 4 {
		t.Fatalf("got %d calls, want 4", calls.Load())
	}
}

func TestGivesUpAfterMaxAttempts(t *testing.T) {
	var calls atomic.Int32
	c, _ := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	if _, err := c.Lookup(context.Background(), "alice"); err == nil {
		t.Fatal("expected an error")
	}
	if calls.Load() != maxAttempts {
		t.Fatalf("got %d calls, want %d", calls.Load(), maxAttempts)
	}
}

func TestDoesNotRetryClientErrors(t *testing.T) {
	var calls atomic.Int32
	c, _ := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"code":400,"error":"bad max_ts"}`)
	})
	_, err := c.Listens(context.Background(), "alice", windowFrom, windowTo)
	if err == nil || errors.Is(err, listens.ErrUserNotFound) {
		t.Fatalf("got %v, want a plain error", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("got %d calls, want 1", calls.Load())
	}
}

func TestTokenHeaderOnlyWhenConfigured(t *testing.T) {
	for _, token := range []string{"", "secret-token"} {
		t.Run(fmt.Sprintf("token=%q", token), func(t *testing.T) {
			var auth, agent string
			c, _ := newTestClient(t, token, func(w http.ResponseWriter, r *http.Request) {
				auth, agent = r.Header.Get("Authorization"), r.Header.Get("User-Agent")
				fmt.Fprint(w, `{"payload":{"count":1}}`)
			})
			if _, err := c.Lookup(context.Background(), "alice"); err != nil {
				t.Fatal(err)
			}
			want := ""
			if token != "" {
				want = "Token " + token
			}
			if auth != want {
				t.Errorf("Authorization = %q, want %q", auth, want)
			}
			if agent == "" || agent == "Go-http-client/1.1" {
				t.Errorf("User-Agent = %q, want the bot's own", agent)
			}
		})
	}
}

func TestRateLimitSpacesRequests(t *testing.T) {
	c, _ := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"payload":{}}`) })
	c.gap = 40 * time.Millisecond
	start := time.Now()
	for range 4 {
		if _, err := c.Lookup(context.Background(), "a"); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 3*c.gap {
		t.Fatalf("4 requests took %s, expected at least %s", elapsed, 3*c.gap)
	}
}

// New's own pacing and backoff, on a fake clock.
func TestProductionPacing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var status []int // status of each request in turn; 200 when used up
		c := New("")
		c.http.Transport = handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if len(status) > 0 {
				w.WriteHeader(status[0])
				status = status[1:]
			}
			fmt.Fprint(w, `{"payload":{"count":1}}`)
		})}
		timed := func() (time.Duration, error) {
			start := time.Now()
			_, err := c.Lookup(t.Context(), "alice")
			return time.Since(start), err
		}

		if took, err := timed(); took != 0 || err != nil {
			t.Errorf("the first request took %s (%v), want no wait", took, err)
		}
		if took, err := timed(); took != time.Second || err != nil {
			t.Errorf("the next request took %s (%v), want 1s", took, err)
		}
		status = []int{500, 429, 503}
		if took, err := timed(); took != 15*time.Second || err != nil {
			t.Errorf("three failures took %s (%v), want a gap of 1s and waits of 2s, 4s and 8s", took, err)
		}
	})
}

func TestListensStopsAtThePageLimit(t *testing.T) {
	var calls atomic.Int64
	c, _ := newTestClient(t, "", func(w http.ResponseWriter, _ *http.Request) {
		writeListens(t, w, []apiListen{listen(windowTo.Unix()-calls.Add(1), "t", "a")})
	})
	c.page = 1
	if _, err := c.Listens(context.Background(), "alice", windowFrom, windowTo); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != maxPages {
		t.Fatalf("made %d requests, want %d", calls.Load(), maxPages)
	}
}

func TestErrorsCarryTheAPIsMessage(t *testing.T) {
	for body, want := range map[string]string{
		`{"code":400,"error":"bad max_ts"}`: "HTTP status 400 Bad Request: bad max_ts",
		`{"code":400}`:                      "HTTP status 400 Bad Request",
		`<html>`:                            "HTTP status 400 Bad Request",
	} {
		c, _ := newTestClient(t, "", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, body)
		})
		if _, err := c.Lookup(context.Background(), "alice"); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("body %s: got %v, want it to end in %q", body, err, want)
		}
	}
}

// hang is a server that accepts a request and never answers it.
type hang struct{}

func (hang) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func TestHungServerIsCutOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New("test-key")
		c.http.Transport = hang{}
		start := time.Now()
		if _, err := c.Lookup(t.Context(), "alice"); err == nil {
			t.Fatal("expected a timeout error")
		}
		if took := time.Since(start); took != 4*20*time.Second+14*time.Second {
			t.Fatalf("took %s, want four 20s timeouts and waits of 2s, 4s and 8s", took)
		}
	})
}

func TestEscapesUserNameInPath(t *testing.T) {
	var path string
	c, _ := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
		fmt.Fprint(w, `{"payload":{"count":1}}`)
	})
	if _, err := c.Lookup(context.Background(), "a/b c"); err != nil {
		t.Fatal(err)
	}
	if path != "/1/user/a%2Fb%20c/listen-count" {
		t.Fatalf("path = %s", path)
	}
}

func TestEachAttemptIsTraced(t *testing.T) {
	spans := tracetest.Record(t)
	c, _ := newTestClient(t, "", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	if _, err := c.Lookup(t.Context(), "alice"); err == nil {
		t.Fatal("expected an error")
	}
	got := spans()
	if len(got) != maxAttempts {
		t.Fatalf("got %d spans, want one per attempt: %q", len(got), got)
	}
	for _, s := range got {
		if !strings.HasPrefix(s, "listenbrainz listen-count !") || !strings.HasSuffix(s, "502 Bad Gateway") {
			t.Errorf("span = %q", s)
		}
	}
}
