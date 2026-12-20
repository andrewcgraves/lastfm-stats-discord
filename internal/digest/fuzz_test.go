package digest

import (
	"strings"
	"testing"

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
