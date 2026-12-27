package digest

import (
	"bytes"
	"math"
	"strconv"
	"time"

	chart "github.com/wcharczuk/go-chart/v2"
	"github.com/wcharczuk/go-chart/v2/drawing"
)

// lineStyles pairs each line's color with the Discord emoji of the same color,
// so the embed's text can be the chart's key. The order keeps neighbours easy
// to tell apart, including for colorblind readers.
var lineStyles = []struct{ emoji, hex string }{
	{"🔵", "55acee"},
	{"🟡", "fdcb58"},
	{"🔴", "dd2e44"},
	{"🟢", "78b159"},
	{"🟣", "aa8ed6"},
	{"🟠", "f4900c"},
	{"⚪", "e6e7e8"},
	{"🟤", "c1694f"},
}

// The chart is drawn at about twice the size Discord shows it, so the text is
// still readable once it is scaled down, including on phones.
const (
	chartWidth   = 900
	chartHeight  = 482
	chartTop     = 24
	chartBottom  = chartHeight - 58
	chartRight   = chartWidth - 34
	chartFont    = 28
	maxGridSteps = 3
)

var (
	chartSurface = drawing.ColorFromHex("2b2d31") // close to Discord's dark embed
	chartText    = drawing.ColorFromHex("949ba4")
	chartGrid    = drawing.ColorFromHex("383a40")
)

// renderLines draws one line per entry of series as a PNG. Each entry holds one
// count per day, and entry i uses lineStyles[i]. It needs at least two days and
// one count above zero.
func renderLines(days []time.Time, series [][]float64) ([]byte, error) {
	r, err := chart.PNG(chartWidth, chartHeight)
	if err != nil {
		return nil, err
	}
	font, err := chart.GetDefaultFont()
	if err != nil {
		return nil, err
	}
	r.SetDPI(72) // makes font sizes pixels
	r.SetFont(font)
	r.SetFontSize(chartFont)
	r.SetFontColor(chartText)

	r.SetFillColor(chartSurface)
	r.MoveTo(0, 0)
	r.LineTo(chartWidth, 0)
	r.LineTo(chartWidth, chartHeight)
	r.LineTo(0, chartHeight)
	r.Close()
	r.Fill()

	var peak float64
	for _, counts := range series {
		for _, c := range counts {
			peak = math.Max(peak, c)
		}
	}
	step := gridStep(peak)
	yMax := step * math.Ceil(peak/step)

	left := r.MeasureText(strconv.Itoa(int(yMax))).Width() + 28
	x := func(day float64) int {
		first := left + 22
		return first + int(math.Round(day*float64(chartRight-first)/float64(len(days)-1)))
	}
	y := func(count float64) int {
		return chartBottom - int(math.Round(count/yMax*(chartBottom-chartTop)))
	}

	r.SetStrokeColor(chartGrid)
	r.SetStrokeWidth(2)
	for v := 0.0; v <= yMax; v += step {
		r.MoveTo(left, y(v))
		r.LineTo(chartWidth-8, y(v))
		r.Stroke()
		label := strconv.Itoa(int(v))
		r.Text(label, left-14-r.MeasureText(label).Width(), y(v)+10)
	}
	for i, d := range days {
		label := d.Format("Mon")
		r.Text(label, x(float64(i))-r.MeasureText(label).Width()/2, chartBottom+44)
	}

	const segments = 20 // per day; enough to look smooth
	for i, counts := range series {
		color := drawing.ColorFromHex(lineStyles[i].hex)
		slopes := curveSlopes(counts)
		r.SetStrokeColor(color)
		r.SetStrokeWidth(6)
		r.MoveTo(x(0), y(counts[0]))
		for s := 1; s <= (len(counts)-1)*segments; s++ {
			day := float64(s) / segments
			r.LineTo(x(day), y(curveAt(counts, slopes, day)))
		}
		r.Stroke()
		for day, c := range counts {
			drawDot(r, x(float64(day)), y(c), 7, color)
		}
	}

	var buf bytes.Buffer
	if err := r.Save(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// gridStep returns the smallest round number (1, 2, 5, 10, 20, …) that covers
// peak in at most maxGridSteps steps.
func gridStep(peak float64) float64 {
	for magnitude := 1.0; ; magnitude *= 10 {
		for _, m := range []float64{1, 2, 5} {
			if peak <= m*magnitude*maxGridSteps {
				return m * magnitude
			}
		}
	}
}

// curveSlopes returns the slope of a monotone cubic curve at each point of v.
// Between two days the curve never rises above or drops below their counts, so
// smoothing doesn't invent peaks.
func curveSlopes(v []float64) []float64 {
	n := len(v)
	m := make([]float64, n)
	m[0], m[n-1] = v[1]-v[0], v[n-1]-v[n-2]
	for i := 1; i < n-1; i++ {
		before, after := v[i]-v[i-1], v[i+1]-v[i]
		if before*after > 0 {
			m[i] = 2 * before * after / (before + after)
		}
	}
	return m
}

// curveAt evaluates the curve through v, with the given slopes, at position t.
func curveAt(v, slopes []float64, t float64) float64 {
	i := min(int(t), len(v)-2)
	u := t - float64(i)
	return (1+2*u)*(1-u)*(1-u)*v[i] + u*(1-u)*(1-u)*slopes[i] +
		u*u*(3-2*u)*v[i+1] + u*u*(u-1)*slopes[i+1]
}

// drawDot fills a circle. The renderer's own Circle comes out squarish at
// this size.
func drawDot(r chart.Renderer, cx, cy int, radius float64, c drawing.Color) {
	const sides = 48
	r.SetFillColor(c)
	for i := range sides {
		sin, cos := math.Sincos(2 * math.Pi * float64(i) / sides)
		px, py := cx+int(math.Round(radius*cos)), cy+int(math.Round(radius*sin))
		if i == 0 {
			r.MoveTo(px, py)
		} else {
			r.LineTo(px, py)
		}
	}
	r.Close()
	r.Fill()
}
