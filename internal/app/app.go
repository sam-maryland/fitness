// Package app is the service layer. The CLI and the MCP server are thin
// transports over these methods; neither contains logic of its own.
package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sam-maryland/fitness/internal/analysis"
	"github.com/sam-maryland/fitness/internal/importer/applehealth"
	"github.com/sam-maryland/fitness/internal/model"
	"github.com/sam-maryland/fitness/internal/store"
)

// App wires the store to the rules.
type App struct {
	Store store.Store
	Loc   *time.Location
	Now   func() time.Time
}

// New returns an App using local time.
func New(s store.Store) *App {
	return &App{Store: s, Loc: time.Local, Now: time.Now}
}

func (a *App) now() time.Time { return a.Now().In(a.Loc) }

// ParseDate accepts YYYY-MM-DD, "today", "yesterday" or "" (today).
func (a *App) ParseDate(s string) (time.Time, error) {
	n := a.now()
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "today":
		return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, a.Loc), nil
	case "yesterday":
		return time.Date(n.Year(), n.Month(), n.Day()-1, 0, 0, 0, 0, a.Loc), nil
	}
	t, err := time.ParseInLocation(model.DateLayout, s, a.Loc)
	if err != nil {
		return t, fmt.Errorf("date %q: want YYYY-MM-DD, today or yesterday", s)
	}
	return t, nil
}

// ---- ingest ----

// IngestResult reports what an ingest changed and what it refused.
type IngestResult struct {
	Workouts store.UpsertResult `json:"workouts"`
	Metrics  store.UpsertResult `json:"metrics"`
	Sleep    store.UpsertResult `json:"sleep"`
	Strength store.UpsertResult `json:"strength"`
	Rejected []model.Rejection  `json:"rejected"`
	Stats    *applehealth.Stats `json:"import_stats,omitempty"`
}

// Ingest validates a canonical batch and upserts what passes.
func (a *App) Ingest(b model.Batch) (IngestResult, error) {
	clean, rej := model.Validate(b, a.now())
	r := IngestResult{Rejected: rej}
	if r.Rejected == nil {
		r.Rejected = []model.Rejection{}
	}
	var err error
	if r.Workouts, err = a.Store.UpsertWorkouts(clean.Workouts); err != nil {
		return r, err
	}
	if r.Metrics, err = a.Store.UpsertMetrics(clean.Metrics); err != nil {
		return r, err
	}
	if r.Sleep, err = a.Store.UpsertSleep(clean.Sleep); err != nil {
		return r, err
	}
	if r.Strength, err = a.Store.UpsertSets(clean.Strength); err != nil {
		return r, err
	}
	return r, nil
}

// ImportAppleHealth backfills from the Health app's export.zip/export.xml.
func (a *App) ImportAppleHealth(path, since string) (IngestResult, error) {
	opt := applehealth.Options{Loc: a.Loc}
	if since != "" {
		t, err := a.ParseDate(since)
		if err != nil {
			return IngestResult{}, err
		}
		opt.Since = t
	}
	b, st, err := applehealth.ImportFile(path, opt)
	if err != nil {
		return IngestResult{}, err
	}
	r, err := a.Ingest(b)
	r.Stats = &st
	return r, err
}

// ---- reads ----

func (a *App) workouts(from, to time.Time) ([]model.Workout, error) {
	ws, err := a.Store.Workouts(from, to)
	if err != nil {
		return nil, err
	}
	return analysis.Dedupe(ws), nil
}

// Week reports plan adherence for the week containing date.
func (a *App) Week(date string) (analysis.WeekReport, error) {
	d, err := a.ParseDate(date)
	if err != nil {
		return analysis.WeekReport{}, err
	}
	ws := model.WeekStart(d)
	plan, err := a.Store.PlanAt(ws.AddDate(0, 0, 6).Format(model.DateLayout))
	if err != nil {
		return analysis.WeekReport{}, err
	}
	wos, err := a.workouts(ws, ws.AddDate(0, 0, 7))
	if err != nil {
		return analysis.WeekReport{}, err
	}
	return analysis.Week(d, plan, wos, a.now()), nil
}

func (a *App) readinessInput(d time.Time) (analysis.ReadinessInput, error) {
	from := d.AddDate(0, 0, -(analysis.BaselineDays + analysis.RecentDays + 2))
	ms, err := a.Store.Metrics(from.Format(model.DateLayout), d.Format(model.DateLayout))
	if err != nil {
		return analysis.ReadinessInput{}, err
	}
	ns, err := a.Store.Sleep(from.Format(model.DateLayout), d.Format(model.DateLayout))
	if err != nil {
		return analysis.ReadinessInput{}, err
	}
	nights := map[string]model.SleepNight{}
	for _, n := range ns {
		nights[n.Date] = n
	}
	wos, err := a.workouts(d.AddDate(0, 0, -36), d.AddDate(0, 0, 1))
	if err != nil {
		return analysis.ReadinessInput{}, err
	}
	return analysis.ReadinessInput{Date: d, Metrics: analysis.SeriesFrom(ms), Sleep: nights, Workouts: wos}, nil
}

// Readiness scores recovery for a date.
func (a *App) Readiness(date string) (analysis.ReadinessReport, error) {
	d, err := a.ParseDate(date)
	if err != nil {
		return analysis.ReadinessReport{}, err
	}
	in, err := a.readinessInput(d)
	if err != nil {
		return analysis.ReadinessReport{}, err
	}
	return analysis.Readiness(in), nil
}

// Today returns the plan for a date adjusted by readiness. Day-specific items
// for that weekday are listed; flexible items still open this week are
// added as options.
func (a *App) Today(date string) (analysis.TodayAdvice, error) {
	d, err := a.ParseDate(date)
	if err != nil {
		return analysis.TodayAdvice{}, err
	}
	in, err := a.readinessInput(d)
	if err != nil {
		return analysis.TodayAdvice{}, err
	}
	rd := analysis.Readiness(in)
	wk, err := a.Week(d.Format(model.DateLayout))
	if err != nil {
		return analysis.TodayAdvice{}, err
	}
	key := d.Format(model.DateLayout)
	var planned []model.PlanItem
	for _, s := range wk.Sessions {
		if s.Date == key && s.Status != "done" {
			planned = append(planned, s.PlanItem)
		}
	}
	var done []analysis.WorkoutSummary
	for _, s := range wk.Sessions {
		if s.Matched != nil && s.Matched.Date == key {
			done = append(done, *s.Matched)
		}
	}
	for _, x := range wk.Extra {
		if x.Date == key {
			done = append(done, x)
		}
	}
	adv := analysis.Advise(d, planned, done, rd)
	for _, s := range wk.Sessions {
		if s.Date == "" && s.Status == "upcoming" {
			adv.Advice = append(adv.Advice, fmt.Sprintf("Still open this week: %d min %s %s.", s.Minutes, s.Intensity, s.Type))
		}
	}
	return adv, nil
}

// Trend returns a weekly series for a metric. Accepts daily metric names,
// "volume_minutes", "sessions", "sleep_hours" or "minutes:<type>".
func (a *App) Trend(metric string, weeks int) (analysis.TrendReport, error) {
	if weeks < 2 || weeks > 104 {
		return analysis.TrendReport{}, errors.New("weeks must be 2-104")
	}
	end, _ := a.ParseDate("")
	start := model.WeekStart(end).AddDate(0, 0, -7*(weeks-1))
	switch {
	case metric == analysis.TrendVolume || metric == analysis.TrendSessions || strings.HasPrefix(metric, analysis.TrendTypePref):
		ws, err := a.workouts(start, end.AddDate(0, 0, 1))
		if err != nil {
			return analysis.TrendReport{}, err
		}
		return analysis.WorkoutTrend(metric, ws, end, weeks), nil
	case metric == analysis.TrendSleep:
		ns, err := a.Store.Sleep(start.Format(model.DateLayout), end.Format(model.DateLayout))
		if err != nil {
			return analysis.TrendReport{}, err
		}
		m := map[string]model.SleepNight{}
		for _, n := range ns {
			m[n.Date] = n
		}
		return analysis.SleepTrend(m, end, weeks), nil
	}
	if _, ok := model.MetricUnits[metric]; !ok {
		return analysis.TrendReport{}, fmt.Errorf("unknown metric %q; try %s", metric, strings.Join(TrendMetrics(), ", "))
	}
	ms, err := a.Store.Metrics(start.Format(model.DateLayout), end.Format(model.DateLayout), metric)
	if err != nil {
		return analysis.TrendReport{}, err
	}
	return analysis.MetricTrend(metric, analysis.SeriesFrom(ms)[metric], end, weeks), nil
}

// TrendMetrics lists every name Trend accepts.
func TrendMetrics() []string {
	out := []string{analysis.TrendVolume, analysis.TrendSessions, analysis.TrendSleep}
	for m := range model.MetricUnits {
		out = append(out, m)
	}
	for _, t := range model.WorkoutTypes {
		out = append(out, analysis.TrendTypePref+t)
	}
	sort.Strings(out)
	return out
}

// History lists deduplicated workouts between two dates (inclusive).
func (a *App) History(from, to string) ([]analysis.WorkoutSummary, error) {
	f, err := a.ParseDate(from)
	if err != nil {
		return nil, err
	}
	t, err := a.ParseDate(to)
	if err != nil {
		return nil, err
	}
	ws, err := a.workouts(f, t.AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	out := make([]analysis.WorkoutSummary, 0, len(ws))
	for _, w := range ws {
		out = append(out, analysis.Summarize(w, a.Loc))
	}
	return out, nil
}

// ---- plan ----

// SetPlan validates and stores a weekly template.
func (a *App) SetPlan(p model.Plan) (model.Plan, error) {
	if p.EffectiveFrom == "" {
		d, _ := a.ParseDate("")
		p.EffectiveFrom = model.WeekStart(d).Format(model.DateLayout)
	}
	if err := model.ValidatePlan(p); err != nil {
		return p, err
	}
	return p, a.Store.SavePlan(p)
}

// CurrentPlan returns the plan in effect on a date (nil if none).
func (a *App) CurrentPlan(date string) (*model.Plan, error) {
	d, err := a.ParseDate(date)
	if err != nil {
		return nil, err
	}
	return a.Store.PlanAt(d.Format(model.DateLayout))
}

// ---- strength ----

// LogResult echoes what was stored plus the next prescription.
type LogResult struct {
	Sets []model.StrengthSet `json:"sets"`
	Next analysis.NextLift   `json:"next"`
}

// LogLift parses shorthand ("squat 3x8@185") and replaces that exercise's
// sets for the date, so re-logging corrects rather than duplicates.
func (a *App) LogLift(date, text string) (LogResult, error) {
	d, err := a.ParseDate(date)
	if err != nil {
		return LogResult{}, err
	}
	key := d.Format(model.DateLayout)
	sets, err := analysis.ParseLift(key, text)
	if err != nil {
		return LogResult{}, err
	}
	clean, rej := model.Validate(model.Batch{Strength: sets}, a.now())
	if len(rej) > 0 {
		return LogResult{}, fmt.Errorf("invalid set: %s", rej[0].Reason)
	}
	if err := a.Store.ReplaceSets(key, clean.Strength[0].Exercise, clean.Strength); err != nil {
		return LogResult{}, err
	}
	next, err := a.NextLift(clean.Strength[0].Exercise)
	return LogResult{Sets: clean.Strength, Next: next}, err
}

// NextLift prescribes the next session for an exercise.
func (a *App) NextLift(exercise string) (analysis.NextLift, error) {
	ex := model.NormalizeExercise(exercise)
	cfg, err := a.Store.Lift(ex)
	if err != nil {
		return analysis.NextLift{}, err
	}
	if cfg == nil {
		d := model.DefaultLift(ex)
		cfg = &d
	}
	hist, err := a.Store.Sets(ex, "0000-01-01", "9999-12-31")
	if err != nil {
		return analysis.NextLift{}, err
	}
	return analysis.Next(*cfg, hist), nil
}

// ConfigureLift sets an exercise's rep range, sets and increment.
func (a *App) ConfigureLift(l model.Lift) (model.Lift, error) {
	l.Exercise = model.NormalizeExercise(l.Exercise)
	switch {
	case l.Exercise == "":
		return l, errors.New("exercise is required")
	case l.Sets < 1 || l.Sets > 10:
		return l, errors.New("sets must be 1-10")
	case l.RepLow < 1 || l.RepHigh < l.RepLow || l.RepHigh > 30:
		return l, errors.New("rep range must satisfy 1 <= low <= high <= 30")
	case l.IncrementLb <= 0 || l.IncrementLb > 50:
		return l, errors.New("increment_lb must be 0-50")
	}
	return l, a.Store.SaveLift(l)
}

// ---- status / export ----

// Status summarizes stored data and data freshness.
type Status struct {
	store.Counts
	LatestMetricDate string `json:"latest_metric_date,omitempty"`
	LatestSleepDate  string `json:"latest_sleep_date,omitempty"`
	StaleWarning     string `json:"stale_warning,omitempty"`
}

// Status reports counts and warns when the data feed seems to have stopped.
func (a *App) Status() (Status, error) {
	c, err := a.Store.Counts()
	if err != nil {
		return Status{}, err
	}
	s := Status{Counts: c}
	today, _ := a.ParseDate("")
	from := today.AddDate(0, 0, -60).Format(model.DateLayout)
	if ms, err := a.Store.Metrics(from, today.Format(model.DateLayout)); err == nil && len(ms) > 0 {
		s.LatestMetricDate = ms[len(ms)-1].Date
	}
	if ns, err := a.Store.Sleep(from, today.Format(model.DateLayout)); err == nil && len(ns) > 0 {
		s.LatestSleepDate = ns[len(ns)-1].Date
	}
	stale := today.AddDate(0, 0, -2).Format(model.DateLayout)
	if s.LatestMetricDate == "" || s.LatestMetricDate < stale {
		s.StaleWarning = "No health metrics in the last 2 days. The sync job may have stopped."
	}
	return s, nil
}

// Snapshot is the full user-owned state for the git data repo.
type Snapshot struct {
	SchemaVersion int                 `json:"schema_version"`
	Month         string              `json:"month"`
	Workouts      []model.Workout     `json:"workouts"`
	Metrics       []model.DailyMetric `json:"metrics"`
	Sleep         []model.SleepNight  `json:"sleep"`
	Strength      []model.StrengthSet `json:"strength"`
}

// Config holds plans and lift settings (not time-partitioned).
type Config struct {
	Plans []model.Plan `json:"plans"`
	Lifts []model.Lift `json:"lifts"`
}

// Export writes one JSON file per month plus config.json into dir. Output is
// sorted and stable, so committing it to git produces clean diffs and the
// SQLite file can always be rebuilt from it.
func (a *App) Export(dir string) ([]string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	ws, err := a.Store.Workouts(time.Unix(0, 0), time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return nil, err
	}
	ms, err := a.Store.Metrics("0000-01-01", "9999-12-31")
	if err != nil {
		return nil, err
	}
	ns, err := a.Store.Sleep("0000-01-01", "9999-12-31")
	if err != nil {
		return nil, err
	}
	ss, err := a.Store.Sets("", "0000-01-01", "9999-12-31")
	if err != nil {
		return nil, err
	}
	months := map[string]*Snapshot{}
	get := func(date string) *Snapshot {
		m := date[:7]
		if months[m] == nil {
			months[m] = &Snapshot{SchemaVersion: model.SchemaVersion, Month: m,
				Workouts: []model.Workout{}, Metrics: []model.DailyMetric{}, Sleep: []model.SleepNight{}, Strength: []model.StrengthSet{}}
		}
		return months[m]
	}
	for _, w := range ws {
		s := get(w.Start.In(a.Loc).Format(model.DateLayout))
		s.Workouts = append(s.Workouts, w)
	}
	for _, m := range ms {
		s := get(m.Date)
		s.Metrics = append(s.Metrics, m)
	}
	for _, n := range ns {
		s := get(n.Date)
		s.Sleep = append(s.Sleep, n)
	}
	for _, x := range ss {
		s := get(x.Date)
		s.Strength = append(s.Strength, x)
	}
	var written []string
	for m, snap := range months {
		p := filepath.Join(dir, "months", m+".json")
		if err := writeJSON(p, snap); err != nil {
			return written, err
		}
		written = append(written, p)
	}
	plans, err := a.Store.Plans()
	if err != nil {
		return written, err
	}
	lifts, err := a.Store.Lifts()
	if err != nil {
		return written, err
	}
	cfg := Config{Plans: plans, Lifts: lifts}
	if cfg.Plans == nil {
		cfg.Plans = []model.Plan{}
	}
	if cfg.Lifts == nil {
		cfg.Lifts = []model.Lift{}
	}
	p := filepath.Join(dir, "config.json")
	if err := writeJSON(p, cfg); err != nil {
		return written, err
	}
	written = append(written, p)
	sort.Strings(written)
	return written, nil
}

// Restore loads an Export directory into the (normally empty) store.
func (a *App) Restore(dir string) (IngestResult, error) {
	var total IngestResult
	files, _ := filepath.Glob(filepath.Join(dir, "months", "*.json"))
	sort.Strings(files)
	for _, f := range files {
		var s Snapshot
		if err := readJSON(f, &s); err != nil {
			return total, fmt.Errorf("%s: %w", f, err)
		}
		r, err := a.Ingest(model.Batch{SchemaVersion: s.SchemaVersion, Workouts: s.Workouts, Metrics: s.Metrics, Sleep: s.Sleep, Strength: s.Strength})
		if err != nil {
			return total, err
		}
		total.Workouts.Inserted += r.Workouts.Inserted
		total.Metrics.Inserted += r.Metrics.Inserted
		total.Sleep.Inserted += r.Sleep.Inserted
		total.Strength.Inserted += r.Strength.Inserted
		total.Rejected = append(total.Rejected, r.Rejected...)
	}
	var cfg Config
	if err := readJSON(filepath.Join(dir, "config.json"), &cfg); err != nil && !errors.Is(err, os.ErrNotExist) {
		return total, err
	}
	for _, p := range cfg.Plans {
		if err := a.Store.SavePlan(p); err != nil {
			return total, err
		}
	}
	for _, l := range cfg.Lifts {
		if err := a.Store.SaveLift(l); err != nil {
			return total, err
		}
	}
	if total.Rejected == nil {
		total.Rejected = []model.Rejection{}
	}
	return total, nil
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
