package analysis

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/sam-maryland/fitness/internal/model"
)

// TrendPoint is one week's aggregate.
type TrendPoint struct {
	WeekStart string   `json:"week_start"`
	Value     *float64 `json:"value"` // nil when no data that week
	N         int      `json:"n"`
}

// TrendReport is a weekly series plus a fitted slope.
type TrendReport struct {
	Metric        string       `json:"metric"`
	Unit          string       `json:"unit"`
	Weeks         []TrendPoint `json:"weeks"`
	SlopePerWeek  *float64     `json:"slope_per_week,omitempty"`
	ChangeOverRun *float64     `json:"change_over_range,omitempty"`
	Direction     string       `json:"direction"` // up | down | flat | insufficient
	Note          string       `json:"note"`
}

// Volume metrics computed from workouts rather than daily metrics.
const (
	TrendVolume   = "volume_minutes" // all workout minutes per week
	TrendSessions = "sessions"       // workout count per week
	TrendSleep    = "sleep_hours"    // mean nightly sleep
	TrendTypePref = "minutes:"       // e.g. minutes:strength
)

// MetricTrend averages a daily metric by ISO week over the last `weeks` weeks ending with end's week.
func MetricTrend(metric string, s Series, end time.Time, weeks int) TrendReport {
	r := TrendReport{Metric: metric, Unit: model.MetricUnits[metric]}
	start := model.WeekStart(end).AddDate(0, 0, -7*(weeks-1))
	for w := 0; w < weeks; w++ {
		ws := start.AddDate(0, 0, 7*w)
		var vals []float64
		for d := 0; d < 7; d++ {
			if v, ok := s[ws.AddDate(0, 0, d).Format(model.DateLayout)]; ok {
				vals = append(vals, v)
			}
		}
		p := TrendPoint{WeekStart: ws.Format(model.DateLayout), N: len(vals)}
		if len(vals) > 0 {
			m, _ := meanSD(vals)
			p.Value = r2(m)
		}
		r.Weeks = append(r.Weeks, p)
	}
	fit(&r)
	return r
}

// WorkoutTrend sums workouts per week. metric is TrendVolume, TrendSessions or "minutes:<type>".
func WorkoutTrend(metric string, ws []model.Workout, end time.Time, weeks int) TrendReport {
	r := TrendReport{Metric: metric, Unit: "min"}
	if metric == TrendSessions {
		r.Unit = "count"
	}
	typ := ""
	if len(metric) > len(TrendTypePref) && metric[:len(TrendTypePref)] == TrendTypePref {
		typ = metric[len(TrendTypePref):]
	}
	start := model.WeekStart(end).AddDate(0, 0, -7*(weeks-1))
	totals := make([]float64, weeks)
	counts := make([]int, weeks)
	for _, w := range ws {
		i := int(model.WeekStart(w.Start.In(end.Location())).Sub(start).Hours() / (24 * 7))
		if i < 0 || i >= weeks || (typ != "" && w.Type != typ) {
			continue
		}
		totals[i] += w.DurationSec / 60
		counts[i]++
	}
	for i := 0; i < weeks; i++ {
		v := totals[i]
		if metric == TrendSessions {
			v = float64(counts[i])
		}
		r.Weeks = append(r.Weeks, TrendPoint{WeekStart: start.AddDate(0, 0, 7*i).Format(model.DateLayout), Value: r2(v), N: counts[i]})
	}
	fit(&r)
	return r
}

// SleepTrend averages nightly sleep hours per week.
func SleepTrend(nights map[string]model.SleepNight, end time.Time, weeks int) TrendReport {
	s := Series{}
	for d, n := range nights {
		s[d] = n.AsleepSec / 3600
	}
	r := MetricTrend(TrendSleep, s, end, weeks)
	r.Unit = "h"
	return r
}

// fit runs least squares over weeks that have data. The current week is
// excluded when it is partial, since a half-finished week would drag
// sums down and look like a decline.
func fit(r *TrendReport) {
	var xs, ys []float64
	for i, p := range r.Weeks {
		if p.Value == nil || (r.Unit != "count" && r.Unit != "min" && p.N == 0) {
			continue
		}
		if i == len(r.Weeks)-1 && (r.Unit == "min" || r.Unit == "count") {
			continue // partial current week
		}
		xs = append(xs, float64(i))
		ys = append(ys, *p.Value)
	}
	if len(xs) < 4 {
		r.Direction, r.Note = "insufficient", "need at least 4 weeks with data"
		return
	}
	mx, _ := meanSD(xs)
	my, _ := meanSD(ys)
	var num, den float64
	for i := range xs {
		num += (xs[i] - mx) * (ys[i] - my)
		den += (xs[i] - mx) * (xs[i] - mx)
	}
	slope := num / den
	r.SlopePerWeek = r2(slope)
	change := slope * (xs[len(xs)-1] - xs[0])
	r.ChangeOverRun = r2(change)
	// "flat" when the fitted change is under 2% of the mean: noise, not a trend.
	switch {
	case slope == 0 || (my != 0 && math.Abs(change) < 0.02*math.Abs(my)):
		r.Direction = "flat"
	case slope > 0:
		r.Direction = "up"
	default:
		r.Direction = "down"
	}
	r.Note = fmt.Sprintf("least-squares fit over %d weeks with data", len(xs))
}

func r2(v float64) *float64 { x := math.Round(v*100) / 100; return &x }

// SeriesFrom builds a Series from metric rows.
func SeriesFrom(ms []model.DailyMetric) map[string]Series {
	out := map[string]Series{}
	for _, m := range ms {
		if out[m.Metric] == nil {
			out[m.Metric] = Series{}
		}
		out[m.Metric][m.Date] = m.Value
	}
	return out
}

// SortedDates returns a series' dates ascending.
func SortedDates(s Series) []string {
	ds := make([]string, 0, len(s))
	for d := range s {
		ds = append(ds, d)
	}
	sort.Strings(ds)
	return ds
}
