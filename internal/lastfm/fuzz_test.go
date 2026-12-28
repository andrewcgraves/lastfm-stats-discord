package lastfm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Last.fm sends a one-element list as a bare object, so a track must decode
// the same way whether or not it is wrapped in an array.
func FuzzRecentTracksOneOrMany(f *testing.F) {
	for _, track := range []string{
		`{"name":"a","artist":{"#text":"Artist A"},"date":{"uts":"1700000100"}}`,
		`{"name":"b","artist":{"#text":"Artist B"},"date":{"uts":1700000200}}`,
		`{"name":"now","artist":{"#text":"X"},"@attr":{"nowplaying":"true"}}`,
		`{"name":"S","artist":{"#text":"A"},"date":{"uts":"12abc"}}`,
		`{"name":"S","artist":{"#text":"A"},"date":{"uts":""}}`,
		`{}`,
	} {
		f.Add([]byte(track))
	}
	f.Fuzz(func(t *testing.T, track []byte) {
		track = bytes.TrimSpace(track)
		if !json.Valid(track) || len(track) == 0 || track[0] != '{' {
			t.Skip()
		}
		var one, many recentTracksResponse
		errOne := json.Unmarshal([]byte(`{"recenttracks":{"track":`+string(track)+`}}`), &one)
		errMany := json.Unmarshal([]byte(`{"recenttracks":{"track":[`+string(track)+`]}}`), &many)
		if (errOne == nil) != (errMany == nil) {
			t.Fatalf("bare object: %v, array of one: %v", errOne, errMany)
		}
		if errOne == nil && !reflect.DeepEqual(one, many) {
			t.Fatalf("bare object decoded to %+v, array of one to %+v", one, many)
		}
	})
}

// handlerTransport answers requests in process, without a socket, so a fuzz
// target is fast and a test can run inside a synctest bubble.
type handlerTransport struct{ http.Handler }

func (h handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

// However many plays a user has and wherever the pages break, Listens returns
// each one once. A page with one play comes back as a bare object.
func FuzzListensReturnsEveryPage(f *testing.F) {
	f.Add(uint8(0), uint8(1))
	f.Add(uint8(7), uint8(3))
	f.Add(uint8(6), uint8(3))
	f.Fuzz(func(t *testing.T, plays, limit uint8) {
		size := max(int(limit), int(plays)/maxRecentPages+1)
		c := New("k")
		c.gap, c.limit = 0, size
		c.http.Transport = handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			var tracks []string
			for i := (page - 1) * size; i < min(page*size, int(plays)); i++ {
				tracks = append(tracks, fmt.Sprintf(`{"name":"%d","artist":{"#text":"A"},"date":{"uts":"%d"}}`, i, windowTo.Unix()-int64(i)))
			}
			body := "[" + strings.Join(tracks, ",") + "]"
			if len(tracks) == 1 {
				body = tracks[0]
			}
			fmt.Fprintf(w, `{"recenttracks":{"track":%s,"@attr":{"totalPages":"%d"}}}`, body, (int(plays)+size-1)/size)
		})}
		got, err := c.Listens(t.Context(), "alice", windowFrom, windowTo)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != int(plays) {
			t.Fatalf("got %d listens, want %d", len(got), plays)
		}
		for i, l := range got {
			if l.Track != strconv.Itoa(i) {
				t.Fatalf("listen %d is %q", i, l.Track)
			}
		}
	})
}

// Last.fm sends numbers as either JSON numbers or strings.
func FuzzFlexInt(f *testing.F) {
	for _, n := range []int64{0, 1, -1, 1_700_000_000, 1<<63 - 1, -1 << 63} {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, n int64) {
		s := strconv.FormatInt(n, 10)
		for _, in := range []string{s, `"` + s + `"`} {
			var got flexInt
			if err := json.Unmarshal([]byte(in), &got); err != nil {
				t.Fatalf("decoding %s: %v", in, err)
			}
			if int64(got) != n {
				t.Fatalf("decoding %s = %d", in, got)
			}
		}
	})
}
