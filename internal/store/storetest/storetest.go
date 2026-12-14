// Package storetest is a contract suite every store.Store must pass. It runs
// against both the in-memory store (which backs the app tests) and SQLite,
// so the two can't drift apart.
package storetest

import (
	"reflect"
	"testing"
	"time"

	"github.com/sam-maryland/fitness/internal/model"
	"github.com/sam-maryland/fitness/internal/store"
)

func f(v float64) *float64 { return &v }
func b(v bool) *bool       { return &v }

// Run runs the contract against stores made by open. Each subtest gets a fresh store.
func Run(t *testing.T, open func(t *testing.T) store.Store) {
	t.Run("workouts", func(t *testing.T) { workouts(t, open(t)) })
	t.Run("metrics", func(t *testing.T) { metrics(t, open(t)) })
	t.Run("sleep", func(t *testing.T) { sleep(t, open(t)) })
	t.Run("sets", func(t *testing.T) { sets(t, open(t)) })
	t.Run("plans", func(t *testing.T) { plans(t, open(t)) })
	t.Run("lifts", func(t *testing.T) { lifts(t, open(t)) })
	t.Run("counts", func(t *testing.T) { counts(t, open(t)) })
}

// must unwraps a (value, error) return. It panics on error, which fails the test with a stack trace.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantResult(t *testing.T, got store.UpsertResult, ins, upd int) {
	t.Helper()
	if got.Inserted != ins || got.Updated != upd {
		t.Fatalf("upsert = %+v, want inserted %d updated %d", got, ins, upd)
	}
}

func workouts(t *testing.T, s store.Store) {
	ny, _ := time.LoadLocation("America/New_York")
	start := time.Date(2026, 12, 10, 19, 30, 0, 0, ny) // 00:30 UTC next day
	ride := model.Workout{ID: "w1", Type: model.TypeCycling, Start: start, End: start.Add(45 * time.Minute),
		DurationSec: 2700, DistanceM: f(20000), EnergyKcal: f(500), AvgHR: f(140), MaxHR: f(170),
		Indoor: b(true), SourceName: "Peloton", Title: "45 min Power Zone"}
	run := model.Workout{ID: "w2", Type: model.TypeRunning, Start: start.Add(24 * time.Hour),
		End: start.Add(24*time.Hour + 30*time.Minute), DurationSec: 1800, Indoor: b(false)}

	wantResult(t, must(s.UpsertWorkouts([]model.Workout{ride, run})), 2, 0)

	// Re-sending with no title keeps the stored title; other fields update.
	again := ride
	again.Title, again.AvgHR = "", f(141)
	wantResult(t, must(s.UpsertWorkouts([]model.Workout{again})), 0, 1)

	got := must(s.Workouts(start.Add(-time.Hour), start.Add(48*time.Hour)))
	if len(got) != 2 {
		t.Fatalf("got %d workouts, want 2", len(got))
	}
	w := got[0]
	if w.ID != "w1" || w.Title != "45 min Power Zone" || *w.AvgHR != 141 || *w.DistanceM != 20000 {
		t.Fatalf("workout = %+v", w)
	}
	if !w.Start.Equal(start) || w.Start.Format(time.RFC3339) != start.Format(time.RFC3339) {
		t.Fatalf("start %v lost its instant or offset, want %v", w.Start, start)
	}
	if w.Indoor == nil || !*w.Indoor || got[1].Indoor == nil || *got[1].Indoor {
		t.Fatalf("indoor flags not preserved: %v %v", w.Indoor, got[1].Indoor)
	}
	if got[1].DistanceM != nil || got[1].AvgHR != nil {
		t.Fatalf("nil fields came back non-nil: %+v", got[1])
	}

	// The range is [from, to) on the instant, regardless of offset.
	if n := len(must(s.Workouts(start.UTC(), start.UTC().Add(time.Minute)))); n != 1 {
		t.Fatalf("from is inclusive: got %d", n)
	}
	if n := len(must(s.Workouts(start.Add(-time.Hour), start))); n != 0 {
		t.Fatalf("to is exclusive: got %d", n)
	}
}

func metrics(t *testing.T, s store.Store) {
	in := []model.DailyMetric{
		{Date: "2026-12-01", Metric: model.MetricHRV, Value: 40},
		{Date: "2026-12-01", Metric: model.MetricRestingHR, Value: 62},
		{Date: "2026-12-02", Metric: model.MetricHRV, Value: 42},
	}
	wantResult(t, must(s.UpsertMetrics(in)), 3, 0)
	wantResult(t, must(s.UpsertMetrics([]model.DailyMetric{{Date: "2026-12-02", Metric: model.MetricHRV, Value: 44}})), 0, 1)

	all := must(s.Metrics("2026-12-01", "2026-12-02"))
	if len(all) != 3 {
		t.Fatalf("got %d metrics, want 3 (toDate is inclusive)", len(all))
	}
	hrv := must(s.Metrics("2026-12-01", "2026-12-31", model.MetricHRV))
	want := []model.DailyMetric{{Date: "2026-12-01", Metric: model.MetricHRV, Value: 40}, {Date: "2026-12-02", Metric: model.MetricHRV, Value: 44}}
	if !reflect.DeepEqual(hrv, want) {
		t.Fatalf("hrv = %+v, want %+v", hrv, want)
	}
	if n := len(must(s.Metrics("2026-12-01", "2026-12-31", model.MetricHRV, model.MetricRestingHR))); n != 3 {
		t.Fatalf("two-metric filter got %d, want 3", n)
	}
}

func sleep(t *testing.T, s store.Store) {
	start := time.Date(2026, 12, 9, 23, 10, 0, 0, time.FixedZone("EST", -5*3600))
	n := model.SleepNight{Date: "2026-12-10", Start: start, End: start.Add(7 * time.Hour), AsleepSec: 6.5 * 3600,
		InBedSec: 7 * 3600, CoreSec: 3 * 3600, DeepSec: 3600, REMSec: 1.5 * 3600, AwakeSec: 1800}
	wantResult(t, must(s.UpsertSleep([]model.SleepNight{n})), 1, 0)
	n.AsleepSec = 6.6 * 3600
	wantResult(t, must(s.UpsertSleep([]model.SleepNight{n})), 0, 1)

	got := must(s.Sleep("2026-12-10", "2026-12-10"))
	if len(got) != 1 {
		t.Fatalf("got %d nights", len(got))
	}
	g := got[0]
	if !g.Start.Equal(n.Start) || !g.End.Equal(n.End) || g.AsleepSec != n.AsleepSec || g.DeepSec != n.DeepSec || g.REMSec != n.REMSec {
		t.Fatalf("night = %+v, want %+v", g, n)
	}
}

func sets(t *testing.T, s store.Store) {
	mk := func(id, date, ex string, no, reps int, lb float64) model.StrengthSet {
		return model.StrengthSet{ID: id, Date: date, Exercise: ex, SetNo: no, Reps: reps, WeightLb: lb}
	}
	in := []model.StrengthSet{
		mk("a1", "2026-12-01", "squat", 1, 8, 185), mk("a2", "2026-12-01", "squat", 2, 8, 185),
		mk("b1", "2026-12-01", "bench", 1, 10, 135),
	}
	in[0].RPE = f(8)
	wantResult(t, must(s.UpsertSets(in)), 3, 0)

	squat := must(s.Sets("squat", "2026-12-01", "2026-12-01"))
	if len(squat) != 2 || squat[0].SetNo != 1 || squat[0].RPE == nil || *squat[0].RPE != 8 || squat[1].RPE != nil {
		t.Fatalf("squat sets = %+v", squat)
	}
	if n := len(must(s.Sets("", "2026-12-01", "2026-12-01"))); n != 3 {
		t.Fatalf("all exercises got %d, want 3", n)
	}

	// A corrected log replaces that exercise's sets for that day only.
	ok(t, s.ReplaceSets("2026-12-01", "squat", []model.StrengthSet{mk("c1", "2026-12-01", "squat", 1, 10, 190)}))
	squat = must(s.Sets("squat", "2026-12-01", "2026-12-01"))
	if len(squat) != 1 || squat[0].ID != "c1" || squat[0].WeightLb != 190 {
		t.Fatalf("after replace squat = %+v", squat)
	}
	if n := len(must(s.Sets("bench", "2026-12-01", "2026-12-01"))); n != 1 {
		t.Fatalf("replace touched bench: %d sets", n)
	}
}

func plans(t *testing.T, s store.Store) {
	if p := must(s.PlanAt("2026-12-01")); p != nil {
		t.Fatalf("empty store returned plan %+v", p)
	}
	p1 := model.Plan{Name: "base", EffectiveFrom: "2026-11-01", Items: []model.PlanItem{{Day: "mon", Type: model.TypeCycling, Minutes: 45, Intensity: "z2"}}}
	p2 := model.Plan{Name: "build", EffectiveFrom: "2026-12-07", Items: []model.PlanItem{{Type: model.TypeStrength, Minutes: 30}}, Notes: "add lifting"}
	ok(t, s.SavePlan(p2))
	ok(t, s.SavePlan(p1))

	for date, want := range map[string]string{"2026-10-31": "", "2026-11-01": "base", "2026-12-06": "base", "2026-12-07": "build", "2027-01-01": "build"} {
		p := must(s.PlanAt(date))
		got := ""
		if p != nil {
			got = p.Name
		}
		if got != want {
			t.Errorf("PlanAt(%s) = %q, want %q", date, got, want)
		}
	}
	all := must(s.Plans())
	if len(all) != 2 || !reflect.DeepEqual(all[0], p1) || !reflect.DeepEqual(all[1], p2) {
		t.Fatalf("Plans() = %+v", all)
	}

	// Saving the same effective date replaces the plan.
	p2.Name = "build v2"
	ok(t, s.SavePlan(p2))
	if all := must(s.Plans()); len(all) != 2 || all[1].Name != "build v2" {
		t.Fatalf("after resave Plans() = %+v", all)
	}
}

func lifts(t *testing.T, s store.Store) {
	if l := must(s.Lift("squat")); l != nil {
		t.Fatalf("missing lift returned %+v", l)
	}
	sq := model.Lift{Exercise: "squat", Sets: 3, RepLow: 8, RepHigh: 12, IncrementLb: 5}
	ok(t, s.SaveLift(sq))
	ok(t, s.SaveLift(model.Lift{Exercise: "bench", Sets: 3, RepLow: 6, RepHigh: 10, IncrementLb: 5}))
	sq.IncrementLb = 10
	ok(t, s.SaveLift(sq))

	if l := must(s.Lift("squat")); l == nil || *l != sq {
		t.Fatalf("Lift(squat) = %+v, want %+v", l, sq)
	}
	all := must(s.Lifts())
	if len(all) != 2 || all[0].Exercise != "bench" || all[1].Exercise != "squat" {
		t.Fatalf("Lifts() = %+v, want bench then squat", all)
	}
}

func counts(t *testing.T, s store.Store) {
	c := must(s.Counts())
	if c != (store.Counts{}) {
		t.Fatalf("empty store counts = %+v", c)
	}
	at := func(d int) time.Time { return time.Date(2026, 12, d, 8, 0, 0, 0, time.UTC) }
	_ = must(s.UpsertWorkouts([]model.Workout{
		{ID: "x", Type: model.TypeRunning, Start: at(3), End: at(3).Add(time.Hour), DurationSec: 3600},
		{ID: "y", Type: model.TypeRunning, Start: at(1), End: at(1).Add(time.Hour), DurationSec: 3600},
	}))
	_ = must(s.UpsertMetrics([]model.DailyMetric{{Date: "2026-12-01", Metric: model.MetricHRV, Value: 40}}))
	_ = must(s.UpsertSleep([]model.SleepNight{{Date: "2026-12-01", Start: at(1), End: at(1), AsleepSec: 1}}))
	_ = must(s.UpsertSets([]model.StrengthSet{{ID: "s", Date: "2026-12-01", Exercise: "squat", SetNo: 1, Reps: 5, WeightLb: 100}}))
	ok(t, s.SavePlan(model.Plan{Name: "p", EffectiveFrom: "2026-12-01"}))

	want := store.Counts{Workouts: 2, MetricRows: 1, SleepNights: 1, StrengthSets: 1, Plans: 1, FirstDate: "2026-12-01", LastDate: "2026-12-03"}
	if c := must(s.Counts()); c != want {
		t.Fatalf("counts = %+v, want %+v", c, want)
	}
}
