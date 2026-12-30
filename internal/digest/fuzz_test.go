package digest

import (
	"strings"
	"testing"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
	"github.com/bwmarrin/discordgo"
)

const markdownSpecials = "\\*_`~|>#[]"

func FuzzEscape(f *testing.F) {
	for _, s := range []string{"", "plain", "*NSYNC", `back\slash`, "[a](b) `c` ~d~ |e| > # _f_", "日本語*"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		escaped := Escape(s)

		var plain strings.Builder
		rs := []rune(escaped)
		for i := 0; i < len(rs); i++ {
			if rs[i] == '\\' {
				i++
				if i == len(rs) {
					t.Fatalf("Escape(%q) = %q ends in a lone backslash", s, escaped)
				}
			} else if strings.ContainsRune(markdownSpecials, rs[i]) {
				t.Fatalf("Escape(%q) = %q leaves %q unescaped", s, escaped, rs[i])
			}
			plain.WriteRune(rs[i])
		}
		if plain.String() != string([]rune(s)) {
			t.Fatalf("Escape(%q) = %q does not read back as the input", s, escaped)
		}
	})
}

func FuzzMessages(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{1})
	f.Add([]byte{255, 255, 1})
	f.Add([]byte{10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10})
	f.Add([]byte{200, 100, 75, 0, 255, 3})
	f.Fuzz(func(t *testing.T, sizes []byte) {
		d := &Digest{}
		for _, n := range sizes {
			d.Embeds = append(d.Embeds, &discordgo.MessageEmbed{Description: strings.Repeat("é", int(n)*16)})
		}

		var sent []*discordgo.MessageEmbed
		for i, m := range d.Messages() {
			if len(m.Embeds) == 0 || len(m.Embeds) > maxEmbedsPerMessage {
				t.Fatalf("message %d has %d embeds", i, len(m.Embeds))
			}
			chars := 0
			for _, e := range m.Embeds {
				chars += embedLength(e)
			}
			if chars > maxEmbedCharacters && len(m.Embeds) > 1 {
				t.Fatalf("message %d has %d characters across %d embeds", i, chars, len(m.Embeds))
			}
			sent = append(sent, m.Embeds...)
		}
		if len(sent) != len(d.Embeds) {
			t.Fatalf("sent %d embeds, want %d", len(sent), len(d.Embeds))
		}
		for i := range sent {
			if sent[i] != d.Embeds[i] {
				t.Fatalf("embed %d was reordered", i)
			}
		}
	})
}

// Text from a listening service reaches a message only through Escape. The
// digest for any track and artist must be the digest for plain words with the
// escaped text put in their place.
func FuzzDigestEscapesServiceText(f *testing.F) {
	f.Add("*Two*", "Artist_A")
	f.Add("`code` [x](https://evil.example)", "||spoiler||")
	f.Add("", "\\")
	f.Fuzz(func(t *testing.T, track, artist string) {
		if len(track)+len(artist) > 400 {
			t.Skip("long enough for an embed to be cut")
		}
		describe := func(track, artist string) string {
			src := &fakeSource{listens: map[string][]listens.Listen{"alice": plays(3, track, artist, 1)}}
			d, err := newBuilder(lastfmOnly(src), []store.User{lfmUser(1, "alice")}).Build(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			return d.Embeds[0].Description
		}
		want := strings.NewReplacer("TRACK", Escape(track), "ARTIST", Escape(artist)).Replace(describe("TRACK", "ARTIST"))
		if got := describe(track, artist); got != want {
			t.Fatalf("track %q by %q:\ngot  %q\nwant %q", track, artist, got, want)
		}
	})
}
