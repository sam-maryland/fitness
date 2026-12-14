package analysis

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/sam-maryland/fitness/internal/model"
)

// ParseLift parses shorthand like:
//
//	squat 3x8@185
//	bench press 8,8,7@135
//	deadlift 1x5@225 rpe8
//	pull up 3x6@0          (bodyweight)
//
// into working sets for one exercise on one date.
func ParseLift(date, text string) ([]model.StrengthSet, error) {
	text = strings.TrimSpace(strings.ToLower(text))
	re := regexp.MustCompile(`^(.+?)\s+((?:\d+x\d+)|(?:\d+(?:\s*,\s*\d+)*))\s*@\s*(\d+(?:\.\d+)?)\s*(?:lbs?)?(?:\s+rpe\s*(\d+(?:\.\d+)?))?$`)
	m := re.FindStringSubmatch(text)
	if m == nil {
		return nil, fmt.Errorf(`could not parse %q: use "exercise SETSxREPS@WEIGHT" or "exercise R,R,R@WEIGHT", optional "rpe N"`, text)
	}
	ex := model.NormalizeExercise(m[1])
	weight, _ := strconv.ParseFloat(m[3], 64)
	var rpe *float64
	if m[4] != "" {
		v, _ := strconv.ParseFloat(m[4], 64)
		rpe = &v
	}
	var reps []int
	if strings.Contains(m[2], "x") {
		parts := strings.SplitN(m[2], "x", 2)
		n, _ := strconv.Atoi(parts[0])
		r, _ := strconv.Atoi(parts[1])
		if n < 1 || n > 20 {
			return nil, fmt.Errorf("set count %d out of range 1-20", n)
		}
		for i := 0; i < n; i++ {
			reps = append(reps, r)
		}
	} else {
		for _, p := range strings.Split(m[2], ",") {
			r, _ := strconv.Atoi(strings.TrimSpace(p))
			reps = append(reps, r)
		}
	}
	sets := make([]model.StrengthSet, len(reps))
	for i, r := range reps {
		sets[i] = model.StrengthSet{Date: date, Exercise: ex, SetNo: i + 1, Reps: r, WeightLb: weight, RPE: rpe}
	}
	return sets, nil
}

// NextLift is the prescription for an exercise's next session.
type NextLift struct {
	Exercise   string   `json:"exercise"`
	WeightLb   float64  `json:"weight_lb"`
	Sets       int      `json:"sets"`
	TargetReps string   `json:"target_reps"`
	Rule       string   `json:"rule"`
	Reason     string   `json:"reason"`
	LastDate   string   `json:"last_date,omitempty"`
	LastSets   []string `json:"last_sets,omitempty"`
}

// Next applies double progression:
//
//  1. Work in a rep range (default 8-12) at a fixed weight.
//  2. When every working set hits the top of the range, add the increment
//     and drop back to the bottom of the range.
//  3. If any set falls below the bottom of the range in two sessions in a
//     row at the same weight, deload 10% (rounded to 5 lb) and build back.
//  4. Otherwise repeat the weight and aim for one more rep per set.
//
// history must contain only this exercise's sets.
func Next(cfg model.Lift, history []model.StrengthSet) NextLift {
	n := NextLift{Exercise: cfg.Exercise, Sets: cfg.Sets}
	sessions := groupByDate(history)
	if len(sessions) == 0 {
		n.TargetReps = fmt.Sprintf("%d-%d", cfg.RepLow, cfg.RepHigh)
		n.Rule = "start"
		n.Reason = fmt.Sprintf("No history. Pick a weight you can lift for %d clean reps with 2-3 left in the tank, then log it.", cfg.RepLow)
		return n
	}
	last := sessions[len(sessions)-1]
	n.LastDate = last[0].Date
	w := topWeight(last)
	working := setsAt(last, w)
	for _, s := range working {
		n.LastSets = append(n.LastSets, fmt.Sprintf("%dx%g", s.Reps, s.WeightLb))
	}
	allTop, anyLow := len(working) >= cfg.Sets, false
	for _, s := range working {
		if s.Reps < cfg.RepHigh {
			allTop = false
		}
		if s.Reps < cfg.RepLow {
			anyLow = true
		}
	}
	prevLow := false
	if len(sessions) >= 2 {
		prev := sessions[len(sessions)-2]
		if topWeight(prev) == w {
			for _, s := range setsAt(prev, w) {
				if s.Reps < cfg.RepLow {
					prevLow = true
				}
			}
		}
	}
	switch {
	case allTop:
		n.WeightLb = w + cfg.IncrementLb
		n.TargetReps = fmt.Sprintf("%d-%d", cfg.RepLow, cfg.RepHigh)
		n.Rule = "increase"
		n.Reason = fmt.Sprintf("All %d sets hit %d reps at %g lb, so add %g lb and restart at %d reps.", len(working), cfg.RepHigh, w, cfg.IncrementLb, cfg.RepLow)
	case anyLow && prevLow:
		n.WeightLb = math.Max(0, math.Round(w*0.9/5)*5)
		n.TargetReps = fmt.Sprintf("%d-%d", cfg.RepLow, cfg.RepHigh)
		n.Rule = "deload"
		n.Reason = fmt.Sprintf("Fell below %d reps at %g lb two sessions running, so drop about 10%% and build back up.", cfg.RepLow, w)
	default:
		n.WeightLb = w
		n.TargetReps = fmt.Sprintf("%d-%d", cfg.RepLow, cfg.RepHigh)
		n.Rule = "repeat"
		n.Reason = fmt.Sprintf("Stay at %g lb and add a rep to each set; move up once all %d sets reach %d.", w, cfg.Sets, cfg.RepHigh)
	}
	return n
}

func groupByDate(sets []model.StrengthSet) [][]model.StrengthSet {
	by := map[string][]model.StrengthSet{}
	for _, s := range sets {
		by[s.Date] = append(by[s.Date], s)
	}
	dates := make([]string, 0, len(by))
	for d := range by {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	out := make([][]model.StrengthSet, len(dates))
	for i, d := range dates {
		ss := by[d]
		sort.Slice(ss, func(a, b int) bool { return ss[a].SetNo < ss[b].SetNo })
		out[i] = ss
	}
	return out
}

// topWeight is the heaviest weight in a session: warm-up sets are ignored.
func topWeight(ss []model.StrengthSet) float64 {
	w := 0.0
	for _, s := range ss {
		w = math.Max(w, s.WeightLb)
	}
	return w
}

func setsAt(ss []model.StrengthSet, w float64) []model.StrengthSet {
	var out []model.StrengthSet
	for _, s := range ss {
		if s.WeightLb == w {
			out = append(out, s)
		}
	}
	return out
}
