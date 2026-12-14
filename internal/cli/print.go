package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/sam-maryland/fitness/internal/analysis"
	"github.com/sam-maryland/fitness/internal/app"
	"github.com/sam-maryland/fitness/internal/model"
)

var dot = map[string]string{"green": "●", "yellow": "◐", "red": "○", "unknown": "·"}

func hr(v *float64) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("  avg %3.0f bpm", *v)
}

func printToday(w io.Writer, v any) {
	t := v.(analysis.TodayAdvice)
	fmt.Fprintf(w, "%s  readiness: %s %s\n", t.Date, dot[t.Readiness.Status], strings.ToUpper(t.Readiness.Status))
	for _, s := range t.Readiness.Signals {
		fmt.Fprintf(w, "  %s %-14s %s\n", dot[s.Status], s.Name, s.Reason)
	}
	if len(t.Done) > 0 {
		fmt.Fprintln(w, "done today:")
		for _, d := range t.Done {
			fmt.Fprintf(w, "  %s %.0f min%s\n", d.Type, d.Minutes, hr(d.AvgHR))
		}
	}
	fmt.Fprintln(w, "advice:")
	for _, a := range t.Advice {
		fmt.Fprintln(w, "  -", a)
	}
}

func printWeek(w io.Writer, v any) {
	r := v.(analysis.WeekReport)
	fmt.Fprintf(w, "week %s → %s", r.WeekStart, r.WeekEnd)
	if r.PlanName != "" {
		fmt.Fprintf(w, "  (%s)", r.PlanName)
	}
	fmt.Fprintln(w)
	if r.PlanName == "" {
		fmt.Fprintln(w, "  no plan set: `workout plan set --file plan.json`")
	}
	for _, s := range r.Sessions {
		when := s.Date
		if when == "" {
			when = "any day   "
		}
		mark := map[string]string{"done": "✓", "missed": "✗", "today": "→", "upcoming": " "}[s.Status]
		line := fmt.Sprintf("  %s %s  %d min %s %s", mark, when, s.Minutes, s.Intensity, s.Type)
		if s.Matched != nil {
			line += fmt.Sprintf("   [%s %.0f min%s]", s.Matched.Date, s.Matched.Minutes, hr(s.Matched.AvgHR))
		}
		fmt.Fprintln(w, line)
	}
	for _, x := range r.Extra {
		fmt.Fprintf(w, "  + %s  %.0f min %s (unplanned)\n", x.Date, x.Minutes, x.Type)
	}
	if r.AdherencePct != nil {
		fmt.Fprintf(w, "adherence %.0f%% (%d of %d due)  ", *r.AdherencePct, r.Completed, dueCount(r))
	}
	fmt.Fprintf(w, "total %.0f min\n", r.TotalMinutes)
}

func dueCount(r analysis.WeekReport) int {
	n := 0
	for _, s := range r.Sessions {
		if s.Status == "done" || s.Status == "missed" {
			n++
		}
	}
	return n
}

func printReadiness(w io.Writer, v any) {
	r := v.(analysis.ReadinessReport)
	fmt.Fprintf(w, "%s  %s %s: %s\n", r.Date, dot[r.Status], strings.ToUpper(r.Status), r.Summary)
	for _, s := range r.Signals {
		fmt.Fprintf(w, "  %s %-14s %s\n", dot[s.Status], s.Name, s.Reason)
	}
}

func printTrend(w io.Writer, v any) {
	r := v.(analysis.TrendReport)
	fmt.Fprintf(w, "%s (%s): %s", r.Metric, r.Unit, r.Direction)
	if r.SlopePerWeek != nil {
		fmt.Fprintf(w, ", %+.2f %s/week", *r.SlopePerWeek, r.Unit)
	}
	fmt.Fprintln(w)
	for _, p := range r.Weeks {
		if p.Value == nil {
			fmt.Fprintf(w, "  %s       -\n", p.WeekStart)
			continue
		}
		fmt.Fprintf(w, "  %s  %8.1f\n", p.WeekStart, *p.Value)
	}
}

func printPlan(w io.Writer, v any) {
	p, ok := v.(*model.Plan)
	if !ok {
		pp := v.(model.Plan)
		p = &pp
	}
	if p == nil {
		fmt.Fprintln(w, "no plan set")
		return
	}
	fmt.Fprintf(w, "%s (from %s)\n", p.Name, p.EffectiveFrom)
	for _, it := range p.Items {
		day := it.Day
		if day == "" {
			day = "any"
		}
		fmt.Fprintf(w, "  %-3s  %3d min %-9s %s  %s\n", day, it.Minutes, it.Intensity, it.Type, it.Note)
	}
}

func printNext(w io.Writer, n analysis.NextLift) {
	if n.Rule == "start" {
		fmt.Fprintf(w, "%s: %s\n", n.Exercise, n.Reason)
		return
	}
	fmt.Fprintf(w, "%s next: %d x %s @ %g lb  [%s]\n  %s\n", n.Exercise, n.Sets, n.TargetReps, n.WeightLb, n.Rule, n.Reason)
}

func printIngest(w io.Writer, v any) {
	r := v.(app.IngestResult)
	fmt.Fprintf(w, "workouts +%d ~%d  metrics +%d ~%d  sleep +%d ~%d  strength +%d ~%d\n",
		r.Workouts.Inserted, r.Workouts.Updated, r.Metrics.Inserted, r.Metrics.Updated,
		r.Sleep.Inserted, r.Sleep.Updated, r.Strength.Inserted, r.Strength.Updated)
	if r.Stats != nil {
		fmt.Fprintf(w, "scanned %d lines, kept %d records\n", r.Stats.LinesScanned, r.Stats.RecordsKept)
	}
	if len(r.Rejected) > 0 {
		fmt.Fprintf(w, "rejected %d:\n", len(r.Rejected))
		for i, x := range r.Rejected {
			if i == 20 {
				fmt.Fprintf(w, "  ... and %d more (use --json)\n", len(r.Rejected)-20)
				break
			}
			fmt.Fprintf(w, "  %s[%d]: %s\n", x.Kind, x.Index, x.Reason)
		}
	}
}

func printStatus(w io.Writer, v any) {
	s := v.(app.Status)
	fmt.Fprintf(w, "workouts %d (%s → %s)  metric rows %d  sleep nights %d  strength sets %d  plans %d\n",
		s.Workouts, s.FirstDate, s.LastDate, s.MetricRows, s.SleepNights, s.StrengthSets, s.Plans)
	fmt.Fprintf(w, "latest metrics %s, latest sleep %s\n", orDash(s.LatestMetricDate), orDash(s.LatestSleepDate))
	if s.StaleWarning != "" {
		fmt.Fprintln(w, "warning:", s.StaleWarning)
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
