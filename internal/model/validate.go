package model

import (
	"fmt"
	"slices"
	"time"
)

// Rejection explains why one record was not accepted.
type Rejection struct {
	Kind   string `json:"kind"`
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// metricRanges are physiologically plausible bounds. Anything outside is
// almost certainly a unit mix-up or a fabricated value, so it is rejected
// rather than silently stored.
var metricRanges = map[string][2]float64{
	MetricRestingHR:      {30, 120},
	MetricHRV:            {5, 250},
	MetricVO2Max:         {15, 90},
	MetricRespiratory:    {6, 30},
	MetricWristTemp:      {30, 40},
	MetricBodyMass:       {30, 250},
	MetricSteps:          {0, 100000},
	MetricActiveEnergy:   {0, 8000},
	MetricCardioRecovery: {1, 80},
}

// Validate normalizes the batch in place (IDs, durations) and returns the
// batch with invalid records removed, plus why each was removed.
func Validate(b Batch, now time.Time) (Batch, []Rejection) {
	var rej []Rejection
	out := Batch{SchemaVersion: SchemaVersion, Source: b.Source}
	if b.SchemaVersion != 0 && b.SchemaVersion != SchemaVersion {
		rej = append(rej, Rejection{Kind: "batch", Reason: fmt.Sprintf("schema_version %d not supported (want %d)", b.SchemaVersion, SchemaVersion)})
		return out, rej
	}
	future := now.Add(36 * time.Hour)

	for i, w := range b.Workouts {
		if reason := checkWorkout(&w, future); reason != "" {
			rej = append(rej, Rejection{"workout", i, reason})
			continue
		}
		out.Workouts = append(out.Workouts, w)
	}
	for i, m := range b.Metrics {
		if reason := checkMetric(m, future); reason != "" {
			rej = append(rej, Rejection{"metric", i, reason})
			continue
		}
		out.Metrics = append(out.Metrics, m)
	}
	for i, s := range b.Sleep {
		if reason := checkSleep(&s, future); reason != "" {
			rej = append(rej, Rejection{"sleep", i, reason})
			continue
		}
		out.Sleep = append(out.Sleep, s)
	}
	for i, s := range b.Strength {
		if reason := checkSet(&s, future); reason != "" {
			rej = append(rej, Rejection{"strength", i, reason})
			continue
		}
		out.Strength = append(out.Strength, s)
	}
	return out, rej
}

func checkWorkout(w *Workout, future time.Time) string {
	if !slices.Contains(WorkoutTypes, w.Type) {
		return fmt.Sprintf("unknown type %q (valid: %v)", w.Type, WorkoutTypes)
	}
	if w.Start.IsZero() || w.End.IsZero() {
		return "start and end are required (RFC 3339 with offset)"
	}
	if !w.End.After(w.Start) {
		return "end must be after start"
	}
	if w.End.After(future) {
		return "workout ends in the future"
	}
	span := w.End.Sub(w.Start).Seconds()
	if w.DurationSec <= 0 {
		w.DurationSec = span
	}
	if w.DurationSec > span+60 {
		return fmt.Sprintf("duration_sec %.0f exceeds start..end span %.0f", w.DurationSec, span)
	}
	if w.DurationSec > 8*3600 {
		return "duration over 8 hours"
	}
	if w.AvgHR != nil && (*w.AvgHR < 35 || *w.AvgHR > 230) {
		return fmt.Sprintf("avg_hr %.0f out of range 35-230", *w.AvgHR)
	}
	if w.MaxHR != nil && (*w.MaxHR < 35 || *w.MaxHR > 230) {
		return fmt.Sprintf("max_hr %.0f out of range 35-230", *w.MaxHR)
	}
	if w.AvgHR != nil && w.MaxHR != nil && *w.AvgHR > *w.MaxHR {
		return "avg_hr greater than max_hr"
	}
	if w.DistanceM != nil && (*w.DistanceM < 0 || *w.DistanceM > 300000) {
		return "distance_m out of range 0-300000"
	}
	if w.EnergyKcal != nil && (*w.EnergyKcal < 0 || *w.EnergyKcal > 5000) {
		return "energy_kcal out of range 0-5000"
	}
	if w.ID == "" {
		w.ID = DeriveWorkoutID(*w)
	}
	return ""
}

func checkMetric(m DailyMetric, future time.Time) string {
	r, ok := metricRanges[m.Metric]
	if !ok {
		return fmt.Sprintf("unknown metric %q", m.Metric)
	}
	if reason := checkDate(m.Date, future); reason != "" {
		return reason
	}
	if m.Value < r[0] || m.Value > r[1] {
		return fmt.Sprintf("%s value %g outside plausible range %g-%g %s", m.Metric, m.Value, r[0], r[1], MetricUnits[m.Metric])
	}
	return ""
}

func checkSleep(s *SleepNight, future time.Time) string {
	if reason := checkDate(s.Date, future); reason != "" {
		return reason
	}
	if s.AsleepSec <= 0 || s.AsleepSec > 14*3600 {
		return fmt.Sprintf("asleep_sec %.0f outside 0-14h", s.AsleepSec)
	}
	stages := s.CoreSec + s.DeepSec + s.REMSec
	if stages > s.AsleepSec+60 {
		return "core+deep+rem exceeds asleep_sec"
	}
	if !s.Start.IsZero() && !s.End.IsZero() && !s.End.After(s.Start) {
		return "end must be after start"
	}
	return ""
}

func checkSet(s *StrengthSet, future time.Time) string {
	if reason := checkDate(s.Date, future); reason != "" {
		return reason
	}
	s.Exercise = NormalizeExercise(s.Exercise)
	if s.Exercise == "" {
		return "exercise is required"
	}
	if s.SetNo < 1 {
		return "set_no must be >= 1"
	}
	if s.Reps < 1 || s.Reps > 100 {
		return "reps must be 1-100"
	}
	if s.WeightLb < 0 || s.WeightLb > 1500 {
		return "weight_lb must be 0-1500"
	}
	if s.RPE != nil && (*s.RPE < 1 || *s.RPE > 10) {
		return "rpe must be 1-10"
	}
	if s.ID == "" {
		s.ID = DeriveSetID(*s)
	}
	return ""
}

func checkDate(d string, future time.Time) string {
	t, err := time.ParseInLocation(DateLayout, d, future.Location())
	if err != nil {
		return fmt.Sprintf("date %q is not YYYY-MM-DD", d)
	}
	if t.After(future) {
		return "date is in the future"
	}
	return ""
}

// ValidatePlan checks a weekly template.
func ValidatePlan(p Plan) error {
	if _, err := time.Parse(DateLayout, p.EffectiveFrom); err != nil {
		return fmt.Errorf("effective_from %q is not YYYY-MM-DD", p.EffectiveFrom)
	}
	if len(p.Items) == 0 {
		return fmt.Errorf("plan has no items")
	}
	for i, it := range p.Items {
		if it.Day != "" && !slices.Contains(Weekdays, it.Day) {
			return fmt.Errorf("item %d: day %q must be one of %v or empty", i, it.Day, Weekdays)
		}
		if !slices.Contains(WorkoutTypes, it.Type) {
			return fmt.Errorf("item %d: unknown type %q", i, it.Type)
		}
		if it.Minutes < 0 || it.Minutes > 480 {
			return fmt.Errorf("item %d: minutes out of range", i)
		}
	}
	return nil
}
