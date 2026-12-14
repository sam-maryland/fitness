package analysis

import (
	"fmt"
	"math"
	"time"

	"github.com/sam-maryland/fitness/internal/model"
)

// Readiness thresholds. Every signal is compared with your own baseline,
// never a population norm, and uses multi-day averages where single-day
// values are too noisy to act on (HRV especially).
const (
	BaselineDays   = 30 // baseline window, ending before the recent window
	RecentDays     = 7  // recent window for HRV / resting HR
	MinBaselineN   = 10 // need at least this many baseline days to judge
	HRVYellowZ     = -1.0
	HRVRedZ        = -2.0
	RHRYellowBPM   = 3.0 // 7-day mean above baseline by this much
	RHRRedBPM      = 6.0
	SleepYellowHrs = 6.0
	SleepRedHrs    = 5.0
	TempYellowC    = 0.5 // last night vs baseline
	TempRedC       = 1.0
	ACWRYellow     = 1.5 // acute (7d) : chronic (28d weekly avg) training minutes, excluding model.NonTrainingTypes
	ACWRRed        = 2.0
)

// Signal is one input to readiness, with the reason in plain words.
type Signal struct {
	Name   string   `json:"name"`
	Status string   `json:"status"` // green | yellow | red | unknown
	Value  *float64 `json:"value,omitempty"`
	Base   *float64 `json:"baseline,omitempty"`
	Reason string   `json:"reason"`
}

// ReadinessReport is the overall call plus every signal behind it.
type ReadinessReport struct {
	Date    string   `json:"date"`
	Status  string   `json:"status"` // green | yellow | red | unknown
	Summary string   `json:"summary"`
	Signals []Signal `json:"signals"`
}

// Series is one metric's values by date.
type Series map[string]float64

// ReadinessInput is everything readiness needs; the caller loads it.
type ReadinessInput struct {
	Date     time.Time
	Metrics  map[string]Series // metric -> date -> value
	Sleep    map[string]model.SleepNight
	Workouts []model.Workout // at least the last 35 days, deduped
}

// Readiness applies the rules. Missing data yields "unknown" for that
// signal and never counts against you.
func Readiness(in ReadinessInput) ReadinessReport {
	d := in.Date
	r := ReadinessReport{Date: d.Format(model.DateLayout)}
	r.Signals = append(r.Signals,
		hrvSignal(d, in.Metrics[model.MetricHRV]),
		rhrSignal(d, in.Metrics[model.MetricRestingHR]),
		sleepSignal(d, in.Sleep),
		tempSignal(d, in.Metrics[model.MetricWristTemp]),
		loadSignal(d, in.Workouts),
	)
	reds, yellows, known := 0, 0, 0
	for _, s := range r.Signals {
		switch s.Status {
		case "red":
			reds++
			known++
		case "yellow":
			yellows++
			known++
		case "green":
			known++
		}
	}
	switch {
	case known == 0:
		r.Status, r.Summary = "unknown", "Not enough data yet to judge readiness."
	case reds > 0 || yellows >= 2:
		r.Status, r.Summary = "red", "Recovery is compromised: keep today easy (Zone 2 or rest) regardless of plan."
	case yellows == 1:
		r.Status, r.Summary = "yellow", "One warning sign: do planned easy work; downgrade hard sessions to Zone 2."
	default:
		r.Status, r.Summary = "green", "Recovered: train as planned."
	}
	return r
}

// window returns values for dates in [end-days+1, end].
func window(s Series, end time.Time, days int) []float64 {
	var out []float64
	for i := 0; i < days; i++ {
		if v, ok := s[end.AddDate(0, 0, -i).Format(model.DateLayout)]; ok {
			out = append(out, v)
		}
	}
	return out
}

func meanSD(v []float64) (float64, float64) {
	if len(v) == 0 {
		return 0, 0
	}
	var s float64
	for _, x := range v {
		s += x
	}
	m := s / float64(len(v))
	var ss float64
	for _, x := range v {
		ss += (x - m) * (x - m)
	}
	if len(v) < 2 {
		return m, 0
	}
	return m, math.Sqrt(ss / float64(len(v)-1))
}

func r1(v float64) *float64 { x := math.Round(v*10) / 10; return &x }

func hrvSignal(d time.Time, s Series) Signal {
	sig := Signal{Name: "hrv"}
	recent := window(s, d, RecentDays)
	base := window(s, d.AddDate(0, 0, -RecentDays), BaselineDays)
	if len(recent) < 3 || len(base) < MinBaselineN {
		sig.Status, sig.Reason = "unknown", "need 3+ HRV readings this week and 10+ in the prior 30 days"
		return sig
	}
	rm, _ := meanSD(recent)
	bm, bsd := meanSD(base)
	bsd = math.Max(bsd, bm*0.05) // floor so a very stable baseline doesn't make tiny dips look dramatic
	z := (rm - bm) / bsd
	sig.Value, sig.Base = r1(rm), r1(bm)
	pct := (rm - bm) / bm * 100
	switch {
	case z <= HRVRedZ:
		sig.Status = "red"
	case z <= HRVYellowZ:
		sig.Status = "yellow"
	default:
		sig.Status = "green"
	}
	sig.Reason = fmt.Sprintf("7-day HRV %.0f ms vs 30-day baseline %.0f ms (%+.0f%%, %+.1f SD)", rm, bm, pct, z)
	return sig
}

func rhrSignal(d time.Time, s Series) Signal {
	sig := Signal{Name: "resting_hr"}
	recent := window(s, d, RecentDays)
	base := window(s, d.AddDate(0, 0, -RecentDays), BaselineDays)
	if len(recent) < 3 || len(base) < MinBaselineN {
		sig.Status, sig.Reason = "unknown", "need 3+ resting HR readings this week and 10+ in the prior 30 days"
		return sig
	}
	rm, _ := meanSD(recent)
	bm, _ := meanSD(base)
	diff := rm - bm
	sig.Value, sig.Base = r1(rm), r1(bm)
	switch {
	case diff >= RHRRedBPM:
		sig.Status = "red"
	case diff >= RHRYellowBPM:
		sig.Status = "yellow"
	default:
		sig.Status = "green"
	}
	sig.Reason = fmt.Sprintf("7-day resting HR %.0f bpm vs baseline %.0f bpm (%+.1f)", rm, bm, diff)
	return sig
}

func sleepSignal(d time.Time, nights map[string]model.SleepNight) Signal {
	sig := Signal{Name: "sleep"}
	n, ok := nights[d.Format(model.DateLayout)]
	if !ok {
		sig.Status, sig.Reason = "unknown", "no sleep recorded for last night"
		return sig
	}
	hrs := n.AsleepSec / 3600
	sig.Value = r1(hrs)
	var base []float64
	for i := 1; i <= BaselineDays; i++ {
		if b, ok := nights[d.AddDate(0, 0, -i).Format(model.DateLayout)]; ok {
			base = append(base, b.AsleepSec/3600)
		}
	}
	bm := 0.0
	if len(base) >= MinBaselineN {
		bm, _ = meanSD(base)
		sig.Base = r1(bm)
	}
	switch {
	case hrs < SleepRedHrs:
		sig.Status = "red"
	case hrs < SleepYellowHrs || (bm > 0 && hrs < bm-1.5):
		sig.Status = "yellow"
	default:
		sig.Status = "green"
	}
	if bm > 0 {
		sig.Reason = fmt.Sprintf("slept %.1f h last night vs %.1f h average", hrs, bm)
	} else {
		sig.Reason = fmt.Sprintf("slept %.1f h last night", hrs)
	}
	return sig
}

func tempSignal(d time.Time, s Series) Signal {
	sig := Signal{Name: "wrist_temp"}
	v, ok := s[d.Format(model.DateLayout)]
	base := window(s, d.AddDate(0, 0, -1), BaselineDays)
	if !ok || len(base) < MinBaselineN {
		sig.Status, sig.Reason = "unknown", "no wrist temperature last night or not enough baseline"
		return sig
	}
	bm, _ := meanSD(base)
	dev := v - bm
	sig.Value, sig.Base = r1(dev), r1(0)
	switch {
	case dev >= TempRedC:
		sig.Status = "red"
	case dev >= TempYellowC:
		sig.Status = "yellow"
	default:
		sig.Status = "green"
	}
	sig.Reason = fmt.Sprintf("overnight wrist temp %+.2f °C vs baseline (elevated temp can mean illness)", dev)
	return sig
}

func loadSignal(d time.Time, ws []model.Workout) Signal {
	sig := Signal{Name: "training_load"}
	end := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, d.Location()) // load before today
	acuteStart := end.AddDate(0, 0, -7)
	chronicStart := end.AddDate(0, 0, -35)
	var acute, chronic float64
	var oldest time.Time
	for _, w := range ws {
		if model.NonTrainingTypes[w.Type] {
			continue
		}
		if w.Start.Before(end) && !w.Start.Before(chronicStart) {
			if oldest.IsZero() || w.Start.Before(oldest) {
				oldest = w.Start
			}
			chronic += w.DurationSec / 60
			if !w.Start.Before(acuteStart) {
				acute += w.DurationSec / 60
			}
		}
	}
	chronicWeekly := (chronic - acute) / 4 // the 4 weeks before the acute week
	if oldest.IsZero() || oldest.After(chronicStart.AddDate(0, 0, 14)) || chronicWeekly < 30 {
		sig.Status, sig.Reason = "unknown", "need about 4 weeks of workout history to compare load"
		return sig
	}
	ratio := acute / chronicWeekly
	sig.Value, sig.Base = r1(acute), r1(chronicWeekly)
	switch {
	case ratio >= ACWRRed:
		sig.Status = "red"
	case ratio >= ACWRYellow:
		sig.Status = "yellow"
	default:
		sig.Status = "green"
	}
	sig.Reason = fmt.Sprintf("last 7 days %.0f min vs %.0f min/week over the prior 4 weeks (ratio %.2f)", acute, chronicWeekly, ratio)
	return sig
}

// TodayAdvice is the plan for a date adjusted by readiness.
type TodayAdvice struct {
	Date      string           `json:"date"`
	Planned   []model.PlanItem `json:"planned"`
	Done      []WorkoutSummary `json:"done_today"`
	Readiness ReadinessReport  `json:"readiness"`
	Advice    []string         `json:"advice"`
}

// Advise turns planned items + readiness into concrete guidance.
func Advise(date time.Time, planned []model.PlanItem, done []WorkoutSummary, rd ReadinessReport) TodayAdvice {
	a := TodayAdvice{Date: date.Format(model.DateLayout), Planned: planned, Done: done, Readiness: rd}
	if a.Planned == nil {
		a.Planned = []model.PlanItem{}
	}
	if a.Done == nil {
		a.Done = []WorkoutSummary{}
	}
	switch {
	case len(planned) == 0 && len(done) > 0:
		a.Advice = append(a.Advice, "Today's work is done. Recover well.")
	case len(planned) == 0:
		a.Advice = append(a.Advice, "Nothing scheduled today. Rest, or pick up a flexible session from this week.")
	}
	for _, it := range planned {
		hard := model.HardIntensities[it.Intensity]
		label := fmt.Sprintf("%s %s", it.Intensity, it.Type)
		if it.Minutes > 0 {
			label = fmt.Sprintf("%d min %s", it.Minutes, label)
		}
		switch {
		case rd.Status == "red" && hard:
			a.Advice = append(a.Advice, fmt.Sprintf("Swap the %s for 30-45 min easy Zone 2 or rest.", label))
		case rd.Status == "red":
			a.Advice = append(a.Advice, fmt.Sprintf("Keep the %s, shortened and easy, or rest.", label))
		case rd.Status == "yellow" && hard:
			a.Advice = append(a.Advice, fmt.Sprintf("Downgrade the %s to Zone 2 at the same duration.", label))
		default:
			a.Advice = append(a.Advice, fmt.Sprintf("Do the %s as planned.", label))
		}
	}
	return a
}
