package digest

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/bwmarrin/discordgo"
)

const graphDays = 7

// graphStart is the start of the graph's first day: graphDays full calendar
// days (in loc) before the day of now.
func graphStart(now time.Time, loc *time.Location) time.Time {
	now = now.In(loc)
	return time.Date(now.Year(), now.Month(), now.Day()-graphDays, 0, 0, 0, 0, loc)
}

// DailyCounts buckets listens into the graphDays full calendar days (in loc)
// before the day of now. The day of now is left out because it isn't over, so
// it would look like a drop. It returns the start of each day and the number of
// listens on it. Listens outside the window are ignored.
func DailyCounts(ls []listens.Listen, now time.Time, loc *time.Location) ([]time.Time, []float64) {
	start := graphStart(now, loc)
	days := make([]time.Time, graphDays)
	counts := make([]float64, graphDays)
	for i := range days {
		days[i] = start.AddDate(0, 0, i)
	}
	for _, l := range ls {
		ts := l.At.In(loc)
		d := time.Date(ts.Year(), ts.Month(), ts.Day(), 0, 0, 0, 0, loc)
		for i := range days {
			if d.Equal(days[i]) {
				counts[i]++
				break
			}
		}
	}
	return days, counts
}

// graphLine is one user's line in the graph.
type graphLine struct {
	name   string
	counts []float64
	total  int
}

func byTotal(a, b graphLine) int { return cmp.Compare(b.total, a.total) }

// activityGraph charts each user's daily plays and returns the embed that shows
// the chart. The embed's text is the chart's key, so names stay readable at any
// size and take no room from the lines. failed names the users whose listens
// couldn't be fetched. Both results are nil when there is nothing to draw.
func (b *Builder) activityGraph(users []userListens, failed []string, now time.Time) (embed *discordgo.MessageEmbed, f *File, err error) {
	defer func() {
		if r := recover(); r != nil {
			embed, f, err = nil, nil, fmt.Errorf("rendering graph panicked: %v", r)
		}
	}()

	var days []time.Time
	var lines []graphLine
	plays := 0
	for _, u := range users {
		l := graphLine{name: u.user.Name()}
		days, l.counts = DailyCounts(u.listens, now, b.location())
		for _, c := range l.counts {
			l.total += int(c)
		}
		plays += l.total
		lines = append(lines, l)
	}
	if plays == 0 {
		return nil, nil, nil
	}

	// There are only so many colors to tell lines apart by, so the most active
	// users get them.
	ranked := slices.Clone(lines)
	slices.SortStableFunc(ranked, byTotal)
	shown, rest := ranked, []graphLine(nil)
	if len(ranked) > len(lineStyles) {
		shown, rest = ranked[:len(lineStyles)], ranked[len(lineStyles):]
	}

	// Colors follow the users' alphabetical order rather than their rank, so
	// they don't swap whenever someone has a busier week.
	shown = slices.Clone(shown)
	slices.SortStableFunc(shown, func(a, b graphLine) int {
		return cmp.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
	})
	type keyEntry struct {
		graphLine
		emoji string
	}
	var key []keyEntry
	var series [][]float64
	for i, l := range shown {
		key = append(key, keyEntry{l, lineStyles[i].emoji})
		series = append(series, l.counts)
	}
	slices.SortStableFunc(key, func(a, b keyEntry) int { return byTotal(a.graphLine, b.graphLine) })

	png, err := renderLines(days, series)
	if err != nil {
		return nil, nil, err
	}
	f = &File{Name: "plays.png", ContentType: "image/png", Data: png}

	var items []string
	for _, k := range key {
		// No-break spaces keep each emoji, name and total on one line.
		items = append(items, fmt.Sprintf("%s\u00a0**%s**\u00a0%d", k.emoji, Escape(k.name), k.total))
	}
	text := strings.Join(items, "\u2003")
	if len(rest) > 0 {
		var names []string
		for _, l := range rest {
			names = append(names, fmt.Sprintf("%s\u00a0%d", Escape(l.name), l.total))
		}
		text += "\nNot charted: " + strings.Join(names, ", ")
	}
	if len(failed) > 0 {
		var names []string
		for _, n := range failed {
			names = append(names, Escape(n))
		}
		text += "\nCouldn't load: " + strings.Join(names, ", ")
	}

	return &discordgo.MessageEmbed{
		Title:       "Plays per day",
		Description: truncate(text, 4096),
		Color:       brandColor,
		Image:       &discordgo.MessageEmbedImage{URL: "attachment://" + f.Name},
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("%s to %s", days[0].Format("Mon Jan 2"), days[len(days)-1].Format("Mon Jan 2")),
		},
	}, f, nil
}

func (b *Builder) location() *time.Location {
	if b.Location == nil {
		return time.UTC
	}
	return b.Location
}
