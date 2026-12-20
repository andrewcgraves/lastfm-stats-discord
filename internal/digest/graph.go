package digest

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	chart "github.com/wcharczuk/go-chart/v2"
)

const graphDays = 7

// DailyCounts buckets listens into the graphDays calendar days ending on the
// day of now (in loc). It returns the start of each day and the number of
// listens on it. Listens outside the window are ignored.
func DailyCounts(ls []listens.Listen, now time.Time, loc *time.Location) ([]time.Time, []float64) {
	now = now.In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)

	days := make([]time.Time, graphDays)
	counts := make([]float64, graphDays)
	for i := range days {
		days[i] = today.AddDate(0, 0, i-(graphDays-1))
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

// activityGraph charts each user's daily plays. The graph's calendar days fall
// inside the digest's 7×24h window, so the listens already fetched cover them.
func (b *Builder) activityGraph(users []userListens, now time.Time) (f *File, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("rendering graph panicked: %v", r)
		}
	}()

	loc := b.Location
	if loc == nil {
		loc = time.UTC
	}
	// The embed carries the title, so the chart itself doesn't need one.
	graph := chart.Chart{
		Background: chart.Style{Padding: chart.Box{Top: 40, Left: 20, Right: 20, Bottom: 10}},
		YAxis:      chart.YAxis{Name: "Plays"},
	}

	var max float64
	var days []time.Time
	for _, u := range users {
		var counts []float64
		days, counts = DailyCounts(u.listens, now, loc)
		for _, c := range counts {
			if c > max {
				max = c
			}
		}
		graph.Series = append(graph.Series, chart.TimeSeries{
			Name:    u.user.Name,
			XValues: days,
			YValues: counts,
			Style:   chart.Style{StrokeWidth: 3, DotWidth: 4},
		})
	}
	if len(graph.Series) == 0 || max == 0 {
		return nil, nil // nothing worth drawing
	}

	// One labelled tick per day, and whole-number play ticks.
	for _, d := range days {
		graph.XAxis.Ticks = append(graph.XAxis.Ticks, chart.Tick{Value: chart.TimeToFloat64(d), Label: d.Format("Mon 2")})
	}
	step := math.Max(1, math.Ceil(max/5))
	top := step * math.Ceil(max/step)
	graph.YAxis.Range = &chart.ContinuousRange{Min: 0, Max: top}
	for v := 0.0; v <= top; v += step {
		graph.YAxis.Ticks = append(graph.YAxis.Ticks, chart.Tick{Value: v, Label: strconv.Itoa(int(v))})
	}
	graph.Elements = []chart.Renderable{chart.LegendThin(&graph)}

	var buf bytes.Buffer
	if err := graph.Render(chart.PNG, &buf); err != nil {
		return nil, err
	}
	return &File{Name: "plays.png", ContentType: "image/png", Data: buf.Bytes()}, nil
}
