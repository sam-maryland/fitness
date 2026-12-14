// Package analysis holds the deterministic rules: plan adherence, readiness,
// trends and strength progression. Pure functions over model types, so every
// number an agent quotes can be traced to a rule and a test.
package analysis

import (
	"math"
	"sort"
	"time"

	"github.com/sam-maryland/fitness/internal/model"
)

// WeekReport compares a week's plan with what actually happened.
type WeekReport struct {
	WeekStart     string             `json:"week_start"`
	WeekEnd       string             `json:"week_end"`
	PlanName      string             `json:"plan_name,omitempty"`
	Planned       int                `json:"planned_sessions"`
	Completed     int                `json:"completed_sessions"`
	AdherencePct  *float64           `json:"adherence_pct,omitempty"` // nil when no plan, or nothing planned through today
	Sessions      []SessionStatus    `json:"sessions"`
	Extra         []WorkoutSummary   `json:"unplanned_workouts"`
	MinutesByType map[string]float64 `json:"minutes_by_type"`
	TotalMinutes  float64            `json:"total_minutes"`
}

// SessionStatus is one planned item and how it went.
type SessionStatus struct {
	model.PlanItem
	Date    string          `json:"date,omitempty"` // the planned date, when the item has a day
	Status  string          `json:"status"`         // done | missed | upcoming | today
	Matched *WorkoutSummary `json:"matched,omitempty"`
}

// WorkoutSummary is a compact view of a workout for reports.
type WorkoutSummary struct {
	ID      string   `json:"id"`
	Date    string   `json:"date"`
	Type    string   `json:"type"`
	Minutes float64  `json:"minutes"`
	AvgHR   *float64 `json:"avg_hr,omitempty"`
	Source  string   `json:"source,omitempty"`
	Title   string   `json:"title,omitempty"`
}

// Summarize turns a workout into a report row.
func Summarize(w model.Workout, loc *time.Location) WorkoutSummary {
	return WorkoutSummary{
		ID: w.ID, Date: w.Start.In(loc).Format(model.DateLayout), Type: w.Type,
		Minutes: math.Round(w.DurationSec/60*10) / 10, AvgHR: w.AvgHR, Source: w.SourceName, Title: w.Title,
	}
}

// Week builds the report for the week containing day. workouts must already
// be filtered to that week and deduplicated. plan may be nil.
//
// Matching rule: day-specific items are matched first to a workout of the
// same type on that day, then flexible items take any remaining workout of
// that type during the week. A workout satisfies at most one item. Workouts
// shorter than half the planned minutes do not count, so a 10-minute
// warm-up ride does not tick off a 45-minute Zone 2 session.
func Week(day time.Time, plan *model.Plan, workouts []model.Workout, now time.Time) WeekReport {
	loc := day.Location()
	ws := model.WeekStart(day)
	today := now.In(loc).Format(model.DateLayout)
	r := WeekReport{
		WeekStart:     ws.Format(model.DateLayout),
		WeekEnd:       ws.AddDate(0, 0, 6).Format(model.DateLayout),
		MinutesByType: map[string]float64{},
		Sessions:      []SessionStatus{},
		Extra:         []WorkoutSummary{},
	}
	sort.Slice(workouts, func(i, j int) bool { return workouts[i].Start.Before(workouts[j].Start) })
	for _, w := range workouts {
		m := w.DurationSec / 60
		r.MinutesByType[w.Type] = math.Round((r.MinutesByType[w.Type]+m)*10) / 10
		r.TotalMinutes += m
	}
	r.TotalMinutes = math.Round(r.TotalMinutes*10) / 10

	used := make([]bool, len(workouts))
	if plan != nil {
		r.PlanName = plan.Name
		items := make([]SessionStatus, len(plan.Items))
		for i, it := range plan.Items {
			items[i] = SessionStatus{PlanItem: it}
			if it.Day != "" {
				for d := 0; d < 7; d++ {
					if model.Weekdays[d] == it.Day {
						items[i].Date = ws.AddDate(0, 0, d).Format(model.DateLayout)
					}
				}
			}
		}
		matches := func(it model.PlanItem, w model.Workout) bool {
			return w.Type == it.Type && (it.Minutes == 0 || w.DurationSec/60 >= float64(it.Minutes)/2)
		}
		// pass 1: fixed-day items
		for i := range items {
			if items[i].Date == "" {
				continue
			}
			for j, w := range workouts {
				if !used[j] && w.Start.In(loc).Format(model.DateLayout) == items[i].Date && matches(items[i].PlanItem, w) {
					used[j] = true
					s := Summarize(w, loc)
					items[i].Matched = &s
					break
				}
			}
		}
		// pass 2: flexible items take any remaining workout of their type.
		// pass 3: fixed items still open accept a workout moved to another day.
		// Flexible goes first so a moved session never steals the slot a
		// flexible item was waiting for.
		for _, flexible := range []bool{true, false} {
			for i := range items {
				if items[i].Matched != nil || (items[i].Date == "") != flexible {
					continue
				}
				for j, w := range workouts {
					if !used[j] && matches(items[i].PlanItem, w) {
						used[j] = true
						s := Summarize(w, loc)
						items[i].Matched = &s
						break
					}
				}
			}
		}
		due := 0
		for i := range items {
			switch {
			case items[i].Matched != nil:
				items[i].Status = "done"
				r.Completed++
				due++
			case items[i].Date == "":
				if today > r.WeekEnd {
					items[i].Status = "missed"
					due++
				} else {
					items[i].Status = "upcoming"
				}
			case items[i].Date < today:
				items[i].Status = "missed"
				due++
			case items[i].Date == today:
				items[i].Status = "today"
			default:
				items[i].Status = "upcoming"
			}
		}
		r.Planned = len(items)
		r.Sessions = items
		if due > 0 {
			p := math.Round(float64(r.Completed)/float64(due)*1000) / 10
			r.AdherencePct = &p
		}
	}
	for j, w := range workouts {
		if !used[j] {
			r.Extra = append(r.Extra, Summarize(w, loc))
		}
	}
	return r
}

// Dedupe drops workouts that are the same session recorded by two sources
// (e.g. Peloton and the Apple Watch both logging one ride). Two workouts of
// the same type that overlap by more than half of the shorter one are
// treated as one; the one with heart-rate data, then the longer one, wins.
func Dedupe(ws []model.Workout) []model.Workout {
	sort.Slice(ws, func(i, j int) bool { return ws[i].Start.Before(ws[j].Start) })
	keep := make([]bool, len(ws))
	for i := range keep {
		keep[i] = true
	}
	better := func(a, b model.Workout) bool { // is a better than b
		if (a.AvgHR != nil) != (b.AvgHR != nil) {
			return a.AvgHR != nil
		}
		return a.DurationSec > b.DurationSec
	}
	for i := range ws {
		if !keep[i] {
			continue
		}
		for j := i + 1; j < len(ws) && ws[j].Start.Before(ws[i].End); j++ {
			if !keep[j] || ws[i].Type != ws[j].Type {
				continue
			}
			overlap := minTime(ws[i].End, ws[j].End).Sub(ws[j].Start).Seconds()
			shorter := math.Min(ws[i].End.Sub(ws[i].Start).Seconds(), ws[j].End.Sub(ws[j].Start).Seconds())
			if overlap > shorter/2 {
				if better(ws[j], ws[i]) {
					keep[i] = false
					break
				}
				keep[j] = false
			}
		}
	}
	out := ws[:0:0]
	for i, w := range ws {
		if keep[i] {
			out = append(out, w)
		}
	}
	return out
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
