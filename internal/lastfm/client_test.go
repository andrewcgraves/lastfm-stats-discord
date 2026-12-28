package lastfm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/tracetest"
)

// newTestClient points a client at handler with retries and rate limiting
// made instant.
func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := New("test-key")
	c.baseURL = srv.URL + "/2.0/"
	c.backoff = func(int) time.Duration { return 0 }
	c.gap = 0
	return c
}

var (
	windowFrom = time.Unix(1_700_000_000, 0)
	windowTo   = windowFrom.Add(7 * 24 * time.Hour)
)

func TestListensPaginatesAndSkipsNowPlaying(t *testing.T) {
	var pages []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("method") != "user.getRecentTracks" || q.Get("user") != "alice" ||
			q.Get("api_key") != "test-key" || q.Get("format") != "json" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		if q.Get("from") != strconv.FormatInt(windowFrom.Unix(), 10) || q.Get("to") != strconv.FormatInt(windowTo.Unix(), 10) {
			t.Errorf("bad window: %s", r.URL.RawQuery)
		}
		if q.Get("limit") != "200" {
			t.Errorf("limit = %s, want 200 (the API maximum)", q.Get("limit"))
		}
		pages = append(pages, q.Get("page"))
		switch q.Get("page") {
		case "1":
			fmt.Fprint(w, `{"recenttracks":{"track":[
				{"name":"playing","artist":{"#text":"Now"},"@attr":{"nowplaying":"true"}},
				{"name":"a","artist":{"mbid":"","#text":"Artist A"},"date":{"uts":"1700000100","#text":"x"}},
				{"name":"b","artist":{"#text":"Artist B"},"date":{"uts":"1700000200","#text":"x"}}
			],"@attr":{"page":"1","totalPages":"2","total":"3"}}}`)
		case "2":
			fmt.Fprint(w, `{"recenttracks":{"track":{"name":"c","artist":{"#text":"Artist C"},"date":{"uts":"1700000300"}},"@attr":{"page":"2","totalPages":"2","total":"3"}}}`)
		default:
			t.Errorf("unexpected page %s", q.Get("page"))
		}
	})
	got, err := c.Listens(context.Background(), "alice", windowFrom, windowTo)
	if err != nil {
		t.Fatal(err)
	}
	want := []listens.Listen{
		{At: time.Unix(1700000100, 0), Track: "a", Artist: "Artist A"},
		{At: time.Unix(1700000200, 0), Track: "b", Artist: "Artist B"},
		{At: time.Unix(1700000300, 0), Track: "c", Artist: "Artist C"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if fmt.Sprint(pages) != "[1 2]" {
		t.Fatalf("fetched pages %v", pages)
	}
}

func TestListensEmptyShapes(t *testing.T) {
	tests := map[string]string{
		"empty array":    `{"recenttracks":{"track":[],"@attr":{"totalPages":"0"}}}`,
		"missing tracks": `{"recenttracks":{"@attr":{"totalPages":"0"}}}`,
		"null tracks":    `{"recenttracks":{"track":null}}`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) })
			got, err := c.Listens(context.Background(), "u", windowFrom, windowTo)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 0 {
				t.Fatalf("got %+v, want no listens", got)
			}
		})
	}
}

func TestListensDropsEntriesOutsideTheWindow(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"recenttracks":{"track":[
			{"name":"before","artist":{"#text":"A"},"date":{"uts":"%d"}},
			{"name":"inside","artist":{"#text":"A"},"date":{"uts":"%d"}},
			{"name":"after","artist":{"#text":"A"},"date":{"uts":"%d"}}
		],"@attr":{"totalPages":"1"}}}`, windowFrom.Unix()-1, windowFrom.Unix(), windowTo.Unix()+1)
	})
	got, err := c.Listens(context.Background(), "u", windowFrom, windowTo)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Track != "inside" {
		t.Fatalf("got %+v, want only the listen inside [from, to]", got)
	}
}

func TestLookupReturnsCanonicalName(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("method") != "user.getInfo" || q.Get("user") != "alice" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		fmt.Fprint(w, `{"user":{"name":"Alice","playcount":"1234","url":"https://www.last.fm/user/Alice"}}`)
	})
	name, err := c.Lookup(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if name != "Alice" {
		t.Fatalf("got %q, want Alice", name)
	}
}

func TestUserNotFound(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":6,"message":"User not found","links":[]}`)
	})
	_, err := c.Lookup(context.Background(), "nobody")
	if !errors.Is(err, listens.ErrUserNotFound) {
		t.Fatalf("got %v, want ErrUserNotFound", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 6 {
		t.Fatalf("error should carry the API error, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("a missing user must not be retried, got %d calls", calls.Load())
	}
}

func TestRetriesTransientFailures(t *testing.T) {
	failures := []func(w http.ResponseWriter){
		func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
		func(w http.ResponseWriter) { fmt.Fprint(w, `{"error":29,"message":"Rate limit exceeded"}`) },
		func(w http.ResponseWriter) { fmt.Fprint(w, `<html>oops</html>`) },
	}
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		if n <= len(failures) {
			failures[n-1](w)
			return
		}
		fmt.Fprint(w, `{"user":{"name":"Alice"}}`)
	})
	name, err := c.Lookup(context.Background(), "alice")
	if err != nil {
		t.Fatalf("expected success after retries, got %v", err)
	}
	if name != "Alice" || calls.Load() != 4 {
		t.Fatalf("got %q after %d calls", name, calls.Load())
	}
}

func TestGivesUpAfterMaxAttempts(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	if _, err := c.Lookup(context.Background(), "alice"); err == nil {
		t.Fatal("expected an error")
	}
	if calls.Load() != 4 {
		t.Fatalf("got %d calls, want 4", calls.Load())
	}
}

func TestDoesNotRetryPermanentErrors(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"error":10,"message":"Invalid API key"}`)
	})
	_, err := c.Listens(context.Background(), "alice", windowFrom, windowTo)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 10 {
		t.Fatalf("got %v, want API error 10", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("got %d calls, want 1", calls.Load())
	}
}

func TestContextCancellationStopsRetries(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		cancel()
		w.WriteHeader(http.StatusInternalServerError)
	})
	c.backoff = func(int) time.Duration { return time.Hour }
	done := make(chan error, 1)
	go func() { _, err := c.Lookup(ctx, "alice"); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected an error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("call did not return after the context was cancelled")
	}
	if calls.Load() != 1 {
		t.Fatalf("got %d calls, want 1", calls.Load())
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

func TestRateLimitSpacesRequests(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"user":{}}`) })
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

// Errors are logged, and Last.fm takes its key in the URL.
func TestErrorsDoNotContainTheAPIKey(t *testing.T) {
	c := newTestClient(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }) // drops the connection
	_, err := c.Lookup(context.Background(), "alice")
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "test-key") {
		t.Fatalf("the error contains the API key: %v", err)
	}
}

// New's own pacing and backoff, on a fake clock.
func TestProductionPacing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var status []int // status of each request in turn; 200 when used up
		c := New("test-key")
		c.http.Transport = handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if len(status) > 0 {
				w.WriteHeader(status[0])
				status = status[1:]
			}
			fmt.Fprint(w, `{"user":{"name":"Alice"}}`)
		})}
		timed := func() (time.Duration, error) {
			start := time.Now()
			_, err := c.Lookup(t.Context(), "alice")
			return time.Since(start), err
		}

		if took, err := timed(); took != 0 || err != nil {
			t.Errorf("the first request took %s (%v), want no wait", took, err)
		}
		if took, err := timed(); took != 250*time.Millisecond || err != nil {
			t.Errorf("the next request took %s (%v), want 250ms", took, err)
		}
		status = []int{500, 429, 503}
		if took, err := timed(); took != 14*time.Second+250*time.Millisecond || err != nil {
			t.Errorf("three failures took %s (%v), want waits of 2s, 4s and 8s", took, err)
		}
	})
}

func TestListensStopsAtThePageLimit(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"recenttracks":{"track":[],"@attr":{"totalPages":"100000"}}}`)
	})
	if _, err := c.Listens(context.Background(), "u", windowFrom, windowTo); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != maxRecentPages {
		t.Fatalf("made %d requests, want %d", calls.Load(), maxRecentPages)
	}
}

func TestGarbageNumbersAreAnError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"recenttracks":{"track":[{"name":"S","artist":{"#text":"A"},"date":{"uts":"12abc"}}]}}`)
	})
	if got, err := c.Listens(context.Background(), "u", windowFrom, windowTo); err == nil {
		t.Fatalf("expected an error, got %+v", got)
	}
}

func TestEachAttemptIsTraced(t *testing.T) {
	spans := tracetest.Record(t)
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	if _, err := c.Lookup(t.Context(), "alice"); err == nil {
		t.Fatal("expected an error")
	}
	got := spans()
	if len(got) != maxAttempts {
		t.Fatalf("got %d spans, want one per attempt: %q", len(got), got)
	}
	for _, s := range got {
		if !strings.HasPrefix(s, "lastfm user.getInfo !") || !strings.HasSuffix(s, "502 Bad Gateway") {
			t.Errorf("span = %q", s)
		}
	}
}
