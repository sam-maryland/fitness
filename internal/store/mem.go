package store

import (
	"sort"
	"time"

	"github.com/sam-maryland/fitness/internal/model"
)

// Mem is an in-memory Store with the same semantics as SQLite. Used in
// tests and handy for dry runs.
type Mem struct {
	workouts map[string]model.Workout
	metrics  map[[2]string]model.DailyMetric
	sleep    map[string]model.SleepNight
	sets     map[string]model.StrengthSet
	plans    map[string]model.Plan
	lifts    map[string]model.Lift
}

// NewMem returns an empty store.
func NewMem() *Mem {
	return &Mem{
		workouts: map[string]model.Workout{}, metrics: map[[2]string]model.DailyMetric{},
		sleep: map[string]model.SleepNight{}, sets: map[string]model.StrengthSet{},
		plans: map[string]model.Plan{}, lifts: map[string]model.Lift{},
	}
}

func upsert[K comparable, V any](m map[K]V, k K, v V, r *UpsertResult) {
	if _, ok := m[k]; ok {
		r.Updated++
	} else {
		r.Inserted++
	}
	m[k] = v
}

func (s *Mem) UpsertWorkouts(ws []model.Workout) (UpsertResult, error) {
	var r UpsertResult
	for _, w := range ws {
		// Like SQLite: an update without a title keeps the stored one.
		if old, ok := s.workouts[w.ID]; ok && w.Title == "" {
			w.Title = old.Title
		}
		upsert(s.workouts, w.ID, w, &r)
	}
	return r, nil
}

func (s *Mem) UpsertMetrics(ms []model.DailyMetric) (UpsertResult, error) {
	var r UpsertResult
	for _, m := range ms {
		upsert(s.metrics, [2]string{m.Date, m.Metric}, m, &r)
	}
	return r, nil
}

func (s *Mem) UpsertSleep(ns []model.SleepNight) (UpsertResult, error) {
	var r UpsertResult
	for _, n := range ns {
		upsert(s.sleep, n.Date, n, &r)
	}
	return r, nil
}

func (s *Mem) UpsertSets(ss []model.StrengthSet) (UpsertResult, error) {
	var r UpsertResult
	for _, x := range ss {
		upsert(s.sets, x.ID, x, &r)
	}
	return r, nil
}

func (s *Mem) ReplaceSets(date, exercise string, sets []model.StrengthSet) error {
	for id, x := range s.sets {
		if x.Date == date && x.Exercise == exercise {
			delete(s.sets, id)
		}
	}
	_, err := s.UpsertSets(sets)
	return err
}

func (s *Mem) Workouts(from, to time.Time) ([]model.Workout, error) {
	var out []model.Workout
	for _, w := range s.workouts {
		if !w.Start.Before(from) && w.Start.Before(to) {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out, nil
}

func (s *Mem) Metrics(fromDate, toDate string, metrics ...string) ([]model.DailyMetric, error) {
	want := map[string]bool{}
	for _, m := range metrics {
		want[m] = true
	}
	var out []model.DailyMetric
	for _, m := range s.metrics {
		if m.Date >= fromDate && m.Date <= toDate && (len(want) == 0 || want[m.Metric]) {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		return out[i].Metric < out[j].Metric
	})
	return out, nil
}

func (s *Mem) Sleep(fromDate, toDate string) ([]model.SleepNight, error) {
	var out []model.SleepNight
	for _, n := range s.sleep {
		if n.Date >= fromDate && n.Date <= toDate {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out, nil
}

func (s *Mem) Sets(exercise, fromDate, toDate string) ([]model.StrengthSet, error) {
	var out []model.StrengthSet
	for _, x := range s.sets {
		if (exercise == "" || x.Exercise == exercise) && x.Date >= fromDate && x.Date <= toDate {
			out = append(out, x)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		if out[i].Exercise != out[j].Exercise {
			return out[i].Exercise < out[j].Exercise
		}
		return out[i].SetNo < out[j].SetNo
	})
	return out, nil
}

func (s *Mem) SavePlan(p model.Plan) error { s.plans[p.EffectiveFrom] = p; return nil }

func (s *Mem) PlanAt(date string) (*model.Plan, error) {
	var best *model.Plan
	for _, p := range s.plans {
		if p.EffectiveFrom <= date && (best == nil || p.EffectiveFrom > best.EffectiveFrom) {
			p := p
			best = &p
		}
	}
	return best, nil
}

func (s *Mem) Plans() ([]model.Plan, error) {
	var out []model.Plan
	for _, p := range s.plans {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EffectiveFrom < out[j].EffectiveFrom })
	return out, nil
}

func (s *Mem) SaveLift(l model.Lift) error { s.lifts[l.Exercise] = l; return nil }

func (s *Mem) Lift(ex string) (*model.Lift, error) {
	if l, ok := s.lifts[ex]; ok {
		return &l, nil
	}
	return nil, nil
}

func (s *Mem) Lifts() ([]model.Lift, error) {
	var out []model.Lift
	for _, l := range s.lifts {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Exercise < out[j].Exercise })
	return out, nil
}

func (s *Mem) Counts() (Counts, error) {
	c := Counts{Workouts: len(s.workouts), MetricRows: len(s.metrics), SleepNights: len(s.sleep),
		StrengthSets: len(s.sets), Plans: len(s.plans)}
	for _, w := range s.workouts {
		d := w.Start.Format(model.DateLayout)
		if c.FirstDate == "" || d < c.FirstDate {
			c.FirstDate = d
		}
		if d > c.LastDate {
			c.LastDate = d
		}
	}
	return c, nil
}

func (s *Mem) Close() error { return nil }
