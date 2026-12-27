package listenbrainz

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
)

// handlerTransport answers requests in process, without a socket, so a fuzz
// target is fast and a test can run inside a synctest bubble.
type handlerTransport struct{ http.Handler }

func (h handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

// Whatever a user's history looks like and wherever its pages break, Listens
// returns each listen in the window once and nothing else. Each byte of gaps is
// the number of seconds between one listen and the next, so 0 puts two listens
// in the same second.
func FuzzListensReturnsTheWindow(f *testing.F) {
	f.Add([]byte{}, byte(3))
	f.Add([]byte{1, 1, 1, 1, 1, 1, 1}, byte(3))
	f.Add([]byte{5, 0, 9, 0, 200, 1}, byte(2))
	f.Add([]byte{255, 255, 255, 255, 1}, byte(1))
	f.Fuzz(func(t *testing.T, gaps []byte, page byte) {
		from := time.Unix(1_700_000_000, 0)
		to := from.Add(5 * time.Minute)
		// Stay under maxPages, and use pages longer than any run of listens in one second.
		size := 3 + int(page)%20
		gaps = gaps[:min(len(gaps), 40)]
		for i := range gaps {
			if i > 1 && gaps[i] == 0 && gaps[i-1] == 0 {
				gaps[i] = 1
			}
		}

		var history []apiListen // newest first
		var want []string
		ts := to.Unix() + 3
		for i, gap := range gaps {
			ts -= int64(gap)
			track := fmt.Sprint(i)
			history = append(history, listen(ts, track, "A"))
			if at := time.Unix(ts, 0); !at.Before(from) && !at.After(to) {
				want = append(want, track)
			}
		}

		var queries []string
		c := New("")
		c.baseURL, c.gap, c.page = "http://lb.test/1/", 0, size
		c.http.Transport = handlerTransport{fakeHistory(t, history, &queries)}
		ls, err := c.Listens(t.Context(), "alice", from, to)
		if err != nil {
			t.Fatal(err)
		}
		got := tracks(ls)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("gaps %v in pages of %d: got listens %v, want %v (requests %v)", gaps, size, got, want, queries)
		}
	})
}

func tracks(ls []listens.Listen) []string {
	var out []string
	for _, l := range ls {
		out = append(out, l.Track)
	}
	return out
}

// A response body can be anything. Decoding it must never panic, and a listen
// outside the window must never get through.
func FuzzListensBody(f *testing.F) {
	f.Add([]byte(`{"payload":{"count":1,"listens":[{"listened_at":1700000100,"track_metadata":{"artist_name":"A","track_name":"T"}}]}}`))
	f.Add([]byte(`{"payload":{"listens":[{"listened_at":-1,"track_metadata":null},{"listened_at":0}]}}`))
	f.Add([]byte(`{"payload":{"listens":null}}`))
	f.Add([]byte(`{"payload":[]}`))
	f.Add([]byte(`<html>oops</html>`))
	f.Add([]byte(``))
	f.Fuzz(func(t *testing.T, body []byte) {
		c, _ := newTestClient(t, "", nil)
		c.http.Transport = handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })}
		ls, _ := c.Listens(t.Context(), "alice", windowFrom, windowTo)
		for _, l := range ls {
			if l.At.Before(windowFrom) || l.At.After(windowTo) {
				t.Fatalf("listen at %s is outside the window", l.At)
			}
		}
	})
}
