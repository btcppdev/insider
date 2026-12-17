package insider

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type reachChartOption struct {
	Label, URL, Count string
	Active            bool
}

type reachBar struct {
	ReachDay
	Date, Label, Count, Height, Y string
	Value                         int64
}

type reachChart struct {
	Days                            int
	Metric, Label, Note, RangeLabel string
	Ranges, Metrics                 []reachChartOption
	Bars                            []reachBar
	Total, AxisTop, AxisMiddle      string
	FirstDate, MiddleDate, LastDate string
	HasCounts                       bool
}

func reachWindow(r *http.Request, now time.Time) (time.Time, time.Time) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days != 7 && days != 30 && days != 90 {
		days = 30
	}
	end := reachDayStart(now).AddDate(0, 0, 1)
	return end.AddDate(0, 0, -days), end
}

func reachCount(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func makeReachChart(r *http.Request, days []ReachDay) reachChart {
	c := reachChart{Days: len(days), Metric: r.URL.Query().Get("metric")}
	if c.Metric != "preview" && c.Metric != "email" {
		c.Metric = "full"
	}
	link := func(metric string, count int) string {
		q := url.Values{"days": {strconv.Itoa(count)}, "metric": {metric}}
		for _, key := range []string{"q", "author"} {
			if value := r.URL.Query().Get(key); value != "" {
				q.Set(key, value)
			}
		}
		return r.URL.Path + "?" + q.Encode()
	}
	for _, count := range []int{7, 30, 90} {
		c.Ranges = append(c.Ranges, reachChartOption{Label: fmt.Sprintf("%d days", count), URL: link(c.Metric, count), Active: count == len(days)})
	}
	var full, preview, email, max int64
	for _, day := range days {
		full += day.FullViews
		preview += day.PreviewViews
		email += day.EmailOpens
	}
	for _, m := range []struct {
		key, label, note string
		total            int64
	}{
		{"full", "Full article views", "Visible article pages, including repeat visits. Daily website counts begin when tracking is deployed.", full},
		{"preview", "Paywall previews", "Views of the preview before the member line. Daily website counts begin when tracking is deployed.", preview},
		{"email", "Email opens", "Tracked opens, including repeats. Privacy proxies and blocked images affect counts. Undated provider totals are not included.", email},
	} {
		c.Metrics = append(c.Metrics, reachChartOption{Label: m.label, URL: link(m.key, len(days)), Count: reachCount(m.total), Active: c.Metric == m.key})
		if c.Metric == m.key {
			c.Label, c.Note, c.Total = m.label, m.note, reachCount(m.total)
			c.HasCounts = m.total > 0
		}
	}
	for _, day := range days {
		n := day.FullViews
		if c.Metric == "preview" {
			n = day.PreviewViews
		}
		if c.Metric == "email" {
			n = day.EmailOpens
		}
		if n > max {
			max = n
		}
		c.Bars = append(c.Bars, reachBar{ReachDay: day, Date: day.Day.Format(time.DateOnly), Label: day.Day.Format("Mon, 2 Jan 2006"), Count: reachCount(n), Value: n})
	}
	// Round the axis upward to readable steps without truncating the tallest bar.
	scale := float64(4)
	if max > 4 {
		step := math.Pow(10, math.Floor(math.Log10(float64(max)/4)))
		for _, multiple := range []float64{1, 2, 5, 10} {
			if multiple*step*4 >= float64(max) {
				scale = multiple * step * 4
				break
			}
		}
	}
	c.AxisTop, c.AxisMiddle = reachCount(int64(scale)), reachCount(int64(scale/2))
	for i := range c.Bars {
		height := 100 * float64(c.Bars[i].Value) / scale
		if height > 0 && height < 0.8 {
			height = 0.8
		}
		c.Bars[i].Height = fmt.Sprintf("%.3f", height)
		c.Bars[i].Y = fmt.Sprintf("%.3f", 100-height)
	}
	if len(days) > 0 {
		first, last := days[0].Day, days[len(days)-1].Day
		c.RangeLabel = first.Format("2 Jan 2006") + " – " + last.Format("2 Jan 2006")
		c.FirstDate, c.MiddleDate, c.LastDate = first.Format("2 Jan"), days[len(days)/2].Day.Format("2 Jan"), last.Format("2 Jan")
	}
	return c
}
