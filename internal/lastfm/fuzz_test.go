package lastfm

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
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
