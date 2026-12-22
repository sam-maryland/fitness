package analysis

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/sam-maryland/fitness/internal/model"
)

var ny, _ = time.LoadLocation("America/New_York")

func at(date string, hour int) time.Time {
	d, _ := time.ParseInLocation(model.DateLayout, date, ny)
	return d.Add(time.Duration(hour) * time.Hour)
}

func wo(typ, date string, hour, minutes int, src string) model.Workout {
	s := at(date, hour)
	w := model.Workout{Type: typ, Start: s, End: s.Add(time.Duration(minutes) * time.Minute), DurationSec: float64(minutes * 60), SourceName: src}
	w.ID = model.DeriveWorkoutID(w)
	return w
}

func f(v float64) *float64 { return &v }

var plan = &model.Plan{Name: "base", EffectiveFrom: "2026-12-07", Items: []model.PlanItem{
	{Day: "mon", Type: "cycling", Minutes: 45, Intensity: "z2"},
	{Day: "tue", Type: "strength", Minutes: 40, Intensity: "heavy"},
	{Day: "wed", Type: "running", Minutes: 30, Intensity: "easy"},
	{Day: "fri", Type: "cycling", Minutes: 30, Intensity: "intervals"},
	{Type: "cycling", Minutes: 60, Intensity: "long"},
}}

func TestWeekMatching(t *testing.T) {
	// Week of Mon 2026-12-07; "now" is Thu 12-10 noon.
	ws := []model.Workout{
		wo("cycling", "2026-12-07", 7, 45, "Peloton"),  // mon z2: done
		wo("cycling", "2026-12-07", 18, 10, "Peloton"), // 10 min warm-up: too short for the flexible 60 → unplanned
		wo("running", "2026-12-09", 7, 32, "Watch"),    // wed: done
		wo("cycling", "2026-12-10", 7, 65, "Peloton"),  // thu: satisfies flexible long ride
		wo("yoga", "2026-12-10", 20, 20, "Peloton"),    // unplanned
	}
	r := Week(at("2026-12-10", 0), plan, ws, at("2026-12-10", 12))
	status := map[string]string{}
	for _, s := range r.Sessions {
		status[s.Day+"/"+s.Type] = s.Status
	}
	want := map[string]string{"mon/cycling": "done", "tue/strength": "missed", "wed/running": "done", "fri/cycling": "upcoming", "/cycling": "done"}
	for k, v := range want {
		if status[k] != v {
			t.Errorf("%s = %q, want %q", k, status[k], v)
		}
	}
	if r.Completed != 3 || r.AdherencePct == nil || *r.AdherencePct != 75 {
		t.Errorf("completed %d adherence %v, want 3 and 75%% (3 of 4 due)", r.Completed, r.AdherencePct)
	}
	if len(r.Extra) != 2 {
		t.Errorf("want 2 unplanned (warm-up, yoga), got %+v", r.Extra)
	}
	if r.TotalMinutes != 172 {
		t.Errorf("total minutes %v want 172", r.TotalMinutes)
	}
}

func TestDedupe(t *testing.T) {
	a := wo("cycling", "2026-12-07", 7, 45, "Peloton")
	b := wo("cycling", "2026-12-07", 7, 46, "Apple Watch")
	b.AvgHR = f(130)
	c := wo("strength", "2026-12-07", 7, 20, "Peloton") // different type, same time: keep
	d := wo("cycling", "2026-12-07", 18, 30, "Peloton") // later, no overlap: keep
	out := Dedupe([]model.Workout{a, b, c, d})
	if len(out) != 3 {
		t.Fatalf("want 3 after dedupe, got %d", len(out))
	}
	for _, w := range out {
		if w.ID == a.ID {
			t.Error("kept the Peloton copy without HR; the Watch copy with HR should win")
		}
	}
}

func series(start string, days int, v func(i int) float64) Series {
	s := Series{}
	d, _ := time.ParseInLocation(model.DateLayout, start, ny)
	for i := 0; i < days; i++ {
		s[d.AddDate(0, 0, i).Format(model.DateLayout)] = v(i)
	}
	return s
}

func TestReadiness(t *testing.T) {
	day := at("2026-12-14", 0)
	// 37 days ending 12-14: 30 baseline days then 7 recent days.
	hrv := series("2026-11-08", 37, func(i int) float64 {
		if i >= 30 {
			return 38 // recent dip
		}
		return 50 + float64(i%3) // baseline ~51, sd ~0.8 → floored to 5% of mean
	})
	rhr := series("2026-11-08", 37, func(i int) float64 { return 52 })
	sleep := map[string]model.SleepNight{"2026-12-14": {Date: "2026-12-14", AsleepSec: 7.5 * 3600}}

	r := Readiness(ReadinessInput{Date: day, Metrics: map[string]Series{model.MetricHRV: hrv, model.MetricRestingHR: rhr}, Sleep: sleep})
	got := map[string]string{}
	for _, s := range r.Signals {
		got[s.Name] = s.Status
	}
	if got["hrv"] != "red" || got["resting_hr"] != "green" || got["sleep"] != "green" || got["respiratory_rate"] != "unknown" || got["wrist_temp"] != "unknown" || got["training_load"] != "unknown" {
		t.Errorf("signals %v", got)
	}
	if r.Status != "red" {
		t.Errorf("overall %s, want red", r.Status)
	}

	empty := Readiness(ReadinessInput{Date: day})
	if empty.Status != "unknown" {
		t.Errorf("no data should be unknown, got %s", empty.Status)
	}

	adv := Advise(day, []model.PlanItem{{Type: "cycling", Minutes: 30, Intensity: "intervals"}}, nil, r)
	if !strings.Contains(adv.Advice[0], "Swap") {
		t.Errorf("red readiness should swap intervals: %v", adv.Advice)
	}
}

func signalByName(r ReadinessReport, name string) Signal {
	for _, s := range r.Signals {
		if s.Name == name {
			return s
		}
	}
	return Signal{}
}

func TestRespiratoryRateSpikeDec22(t *testing.T) {
	day := at("2026-12-22", 0)
	// 30-day baseline ending 12-21 around 16.36 breaths/min, SD ~0.69; today jumps to 19.2.
	rr := series("2026-11-22", 30, func(i int) float64 {
		return 16.36 + float64((i%3)-1)*0.69
	})
	rr["2026-12-22"] = 19.2
	sig := respSignal(day, rr)
	if sig.Status != "red" {
		t.Errorf("Dec 22 respiratory spike should be red, got %s: %s", sig.Status, sig.Reason)
	}
	if !strings.Contains(sig.Reason, "illness") {
		t.Errorf("reason should mention illness: %s", sig.Reason)
	}

	r := Readiness(ReadinessInput{Date: day, Metrics: map[string]Series{model.MetricRespiratory: rr}})
	if r.Status != "red" {
		t.Errorf("overall readiness %s, want red from respiratory rate", r.Status)
	}
}

func TestRespiratoryRateMissingIsUnknown(t *testing.T) {
	day := at("2026-12-22", 0)
	hrv := series("2026-11-16", 37, func(int) float64 { return 45 })
	rhr := series("2026-11-16", 37, func(int) float64 { return 55 })
	sleep := map[string]model.SleepNight{"2026-12-22": {Date: "2026-12-22", AsleepSec: 7.5 * 3600}}
	r := Readiness(ReadinessInput{
		Date:    day,
		Metrics: map[string]Series{model.MetricHRV: hrv, model.MetricRestingHR: rhr},
		Sleep:   sleep,
	})
	sig := signalByName(r, "respiratory_rate")
	if sig.Status != "unknown" {
		t.Errorf("missing respiratory rate should be unknown, got %s: %s", sig.Status, sig.Reason)
	}
	if r.Status != "green" {
		t.Errorf("missing respiratory rate should not penalize readiness, got %s", r.Status)
	}
}

func TestAcuteHRVDropDespiteGreenWeek(t *testing.T) {
	day := at("2026-12-22", 0)
	// Baseline ~41 ms with SD large enough that a 7-day mean of ~38 stays green,
	// while Dec 21–22 at 33 and 32 pull the 2-day mean through the acute bar.
	hrv := series("2026-11-16", 30, func(i int) float64 {
		return 41.1 + float64((i%5)-2)*3.85 // SD near 7.7
	})
	week := []float64{44, 49, 40, 38, 42, 33, 32} // Dec 16–22
	start, _ := time.ParseInLocation(model.DateLayout, "2026-12-16", ny)
	for i, v := range week {
		hrv[start.AddDate(0, 0, i).Format(model.DateLayout)] = v
	}
	sig := hrvSignal(day, hrv)
	if sig.Status != "yellow" && sig.Status != "red" {
		t.Errorf("acute HRV drop should flag yellow/red even if the week looks fine, got %s: %s", sig.Status, sig.Reason)
	}
	if !strings.Contains(sig.Reason, "sudden HRV drop") && !strings.Contains(sig.Reason, "last 2 days") {
		t.Errorf("reason should mention the acute drop: %s", sig.Reason)
	}

	// Confirm the 7-day mean alone would still have been green.
	recent := window(hrv, day, RecentDays)
	base := window(hrv, day.AddDate(0, 0, -RecentDays), BaselineDays)
	rm, _ := meanSD(recent)
	bm, bsd := meanSD(base)
	bsd = math.Max(bsd, bm*0.05)
	z := (rm - bm) / bsd
	if z <= HRVYellowZ {
		t.Fatalf("fixture 7-day HRV z=%.2f should still be green so the acute check is what fires", z)
	}
}

func TestAcuteRestingHRSpikeDespiteGreenWeek(t *testing.T) {
	day := at("2026-12-22", 0)
	rhr := series("2026-11-16", 30, func(int) float64 { return 64.7 })
	week := []float64{64, 64, 65, 64, 65, 70, 70} // Dec 16–22; 7-day mean stays under +3
	start, _ := time.ParseInLocation(model.DateLayout, "2026-12-16", ny)
	for i, v := range week {
		rhr[start.AddDate(0, 0, i).Format(model.DateLayout)] = v
	}
	sig := rhrSignal(day, rhr)
	if sig.Status != "yellow" && sig.Status != "red" {
		t.Errorf("acute resting HR spike should flag yellow/red even if the week looks fine, got %s: %s", sig.Status, sig.Reason)
	}
	if !strings.Contains(sig.Reason, "sudden resting HR rise") && !strings.Contains(sig.Reason, "last 2 days") {
		t.Errorf("reason should mention the acute rise: %s", sig.Reason)
	}

	recent := window(rhr, day, RecentDays)
	base := window(rhr, day.AddDate(0, 0, -RecentDays), BaselineDays)
	rm, _ := meanSD(recent)
	bm, _ := meanSD(base)
	if rm-bm >= RHRYellowBPM {
		t.Fatalf("fixture 7-day resting HR diff=%.2f should still be green so the acute check is what fires", rm-bm)
	}
}

func TestNormalSingleDayVarianceNotRed(t *testing.T) {
	day := at("2026-12-22", 0)
	hrv := series("2026-11-16", 37, func(i int) float64 {
		return 41.1 + float64((i%5)-2)*3.85
	})
	// One ordinary low day after a normal yesterday: 2-day mean stays near baseline.
	hrv["2026-12-21"] = 41
	hrv["2026-12-22"] = 34 // about −1 SD, typical daily noise
	if sig := hrvSignal(day, hrv); sig.Status == "red" {
		t.Errorf("normal single-day HRV dip should not be red: %s", sig.Reason)
	}

	rhr := series("2026-11-16", 37, func(int) float64 { return 64.7 })
	rhr["2026-12-21"] = 65
	rhr["2026-12-22"] = 67 // +2.3 bpm, ordinary day-to-day noise
	if sig := rhrSignal(day, rhr); sig.Status == "red" {
		t.Errorf("normal single-day resting HR bump should not be red: %s", sig.Reason)
	}

	rr := series("2026-11-22", 31, func(i int) float64 {
		return 16.36 + float64((i%3)-1)*0.4
	})
	rr["2026-12-22"] = 16.8 // +0.4 breaths/min
	if sig := respSignal(day, rr); sig.Status != "green" {
		t.Errorf("normal respiratory-rate variance should stay green, got %s: %s", sig.Status, sig.Reason)
	}
}

func TestLoadSignal(t *testing.T) {
	day := at("2026-12-14", 0)
	var ws []model.Workout
	for i := 1; i <= 35; i++ { // 30 min/day for 5 weeks = 210 min/week
		d := day.AddDate(0, 0, -i).Format(model.DateLayout)
		mins := 30
		if i <= 7 {
			mins = 70 // last week jumps to 490 min
		}
		ws = append(ws, wo("cycling", d, 7, mins, "Peloton"))
	}
	s := loadSignal(day, ws)
	if s.Status != "red" { // 490/210 = 2.33
		t.Errorf("load %s: %s", s.Status, s.Reason)
	}
}

func TestParseLift(t *testing.T) {
	cases := []struct {
		in    string
		ex    string
		reps  []int
		w     float64
		rpe   bool
		fails bool
	}{
		{"Squat 3x8@185", "squat", []int{8, 8, 8}, 185, false, false},
		{"bench press 8, 8,7 @ 135 lbs", "bench press", []int{8, 8, 7}, 135, false, false},
		{"deadlift 1x5@225 rpe8", "deadlift", []int{5}, 225, true, false},
		{"pull up 3x6@0", "pull up", []int{6, 6, 6}, 0, false, false},
		{"squat heavy", "", nil, 0, false, true},
	}
	for _, c := range cases {
		sets, err := ParseLift("2026-12-14", c.in)
		if c.fails {
			if err == nil {
				t.Errorf("%q should fail", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if sets[0].Exercise != c.ex || sets[0].WeightLb != c.w || len(sets) != len(c.reps) || (sets[0].RPE != nil) != c.rpe {
			t.Errorf("%q parsed to %+v", c.in, sets)
		}
		for i, r := range c.reps {
			if sets[i].Reps != r || sets[i].SetNo != i+1 {
				t.Errorf("%q set %d = %+v", c.in, i, sets[i])
			}
		}
	}
}

func TestProgression(t *testing.T) {
	cfg := model.Lift{Exercise: "squat", Sets: 3, RepLow: 8, RepHigh: 12, IncrementLb: 5}
	mk := func(date string, w float64, reps ...int) []model.StrengthSet {
		var out []model.StrengthSet
		for i, r := range reps {
			out = append(out, model.StrengthSet{Date: date, Exercise: "squat", SetNo: i + 1, Reps: r, WeightLb: w})
		}
		return out
	}
	if n := Next(cfg, nil); n.Rule != "start" {
		t.Errorf("no history: %+v", n)
	}
	h := mk("2026-12-01", 185, 12, 12, 12)
	if n := Next(cfg, h); n.Rule != "increase" || n.WeightLb != 190 {
		t.Errorf("all top: %+v", n)
	}
	h = append(mk("2026-12-01", 135, 10), mk("2026-12-01", 185, 12, 12, 11)...) // warm-up ignored
	if n := Next(cfg, h); n.Rule != "repeat" || n.WeightLb != 185 {
		t.Errorf("one short of top: %+v", n)
	}
	h = append(mk("2026-12-01", 200, 8, 7, 6), mk("2026-12-04", 200, 8, 7, 7)...)
	if n := Next(cfg, h); n.Rule != "deload" || n.WeightLb != 180 {
		t.Errorf("two low sessions: %+v", n)
	}
	h = mk("2026-12-04", 200, 8, 7, 7)
	if n := Next(cfg, h); n.Rule != "repeat" {
		t.Errorf("one low session should repeat, not deload: %+v", n)
	}
}

func TestTrend(t *testing.T) {
	end := at("2026-12-14", 0)                                                      // a Monday
	s := series("2026-09-22", 84, func(i int) float64 { return 40 + float64(i)/7 }) // +1 per week
	r := MetricTrend(model.MetricVO2Max, s, end, 12)
	if r.Direction != "up" || r.SlopePerWeek == nil || *r.SlopePerWeek < 0.9 || *r.SlopePerWeek > 1.1 {
		t.Errorf("trend %+v slope %v", r.Direction, r.SlopePerWeek)
	}
	flat := MetricTrend(model.MetricRestingHR, series("2026-09-22", 84, func(int) float64 { return 52 }), end, 12)
	if flat.Direction != "flat" {
		t.Errorf("constant series should be flat, got %s", flat.Direction)
	}
	few := MetricTrend(model.MetricVO2Max, series("2026-12-07", 8, func(int) float64 { return 40 }), end, 12)
	if few.Direction != "insufficient" {
		t.Errorf("2 weeks of data should be insufficient, got %s", few.Direction)
	}
}

func TestTrendAllZeroIsFlat(t *testing.T) {
	r := WorkoutTrend("minutes:strength", nil, at("2026-12-14", 0), 12)
	if r.Direction != "flat" {
		t.Errorf("no strength at all should be flat, got %s", r.Direction)
	}
}

func TestLoadIgnoresGolf(t *testing.T) {
	day := at("2026-12-14", 0)
	var ws []model.Workout
	for i := 1; i <= 35; i++ {
		ws = append(ws, wo("cycling", day.AddDate(0, 0, -i).Format(model.DateLayout), 7, 30, "Peloton"))
	}
	for i := 1; i <= 3; i++ { // three 4-hour rounds this week
		ws = append(ws, wo("golf", day.AddDate(0, 0, -i).Format(model.DateLayout), 12, 240, "WHOOP"))
	}
	if s := loadSignal(day, ws); s.Status != "green" {
		t.Errorf("golf should not count as training load: %s", s.Reason)
	}
}
