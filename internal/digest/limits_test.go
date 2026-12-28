package digest

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/store"
	"github.com/bwmarrin/discordgo"
)

func TestMessagesFillTheCharacterLimitExactly(t *testing.T) {
	half := func(extra int) *discordgo.MessageEmbed {
		return &discordgo.MessageEmbed{
			Author:      &discordgo.MessageEmbedAuthor{Name: strings.Repeat("a", 10)},
			Description: strings.Repeat("d", maxEmbedCharacters/2-10+extra),
		}
	}
	if got := sizes((&Digest{Embeds: []*discordgo.MessageEmbed{half(0), half(0)}}).Messages()); got != "2" {
		t.Errorf("6000 characters: message sizes = %s, want 2", got)
	}
	if got := sizes((&Digest{Embeds: []*discordgo.MessageEmbed{half(0), half(1)}}).Messages()); got != "1,1" {
		t.Errorf("6001 characters: message sizes = %s, want 1,1", got)
	}
}

func TestTitlesFillTheirLimitExactly(t *testing.T) {
	const suffix = "'s plays: 0"
	for _, n := range []int{256 - len(suffix), 257 - len(suffix)} {
		name := strings.Repeat("n", n)
		d, err := newBuilder(lastfmOnly(&fakeSource{}), []store.User{lfmUser(1, name)}).Build(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		title := d.Embeds[0].Title
		if whole := name + suffix; len(whole) == 256 && title != whole {
			t.Errorf("a 256 character title was cut to %q", title)
		}
		if n := len([]rune(title)); n != 256 {
			t.Errorf("title is %d characters, want 256", n)
		}
	}
}

func TestUsersWithTheSameNameKeepTheirOrder(t *testing.T) {
	src := &fakeSource{}
	sources := listens.Sources{listens.LastFM: src, listens.ListenBrainz: src}
	d, err := newBuilder(sources, []store.User{lfmUser(1, "Sam"), lbUser(2, "sam"), lfmUser(3, "SAM")}).Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"<@1>", "<@2>", "<@3>"} {
		if !strings.Contains(d.Embeds[i].Description, want) {
			t.Errorf("embed %d is %q, want the one for %s", i, d.Embeds[i].Description, want)
		}
	}
}

// hungSource never answers for user "hung".
type hungSource struct{ fakeSource }

func (s *hungSource) Listens(ctx context.Context, name string, from, to time.Time) ([]listens.Listen, error) {
	if name == "hung" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.fakeSource.Listens(ctx, name, from, to)
}

func TestHungServiceCostsOneUserTheirTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sources := listens.Sources{listens.LastFM: &hungSource{}}
		start := time.Now()
		d, err := newBuilder(sources, []store.User{lfmUser(1, "hung"), lfmUser(2, "ok")}).Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took != 90*time.Second {
			t.Errorf("took %s, want the 90s limit for one user", took)
		}
		if !strings.Contains(d.Embeds[0].Description, "Couldn't load <@1>") || !strings.Contains(d.Embeds[1].Description, "<@2>") {
			t.Errorf("embeds = %q, %q", d.Embeds[0].Description, d.Embeds[1].Description)
		}
	})
}
