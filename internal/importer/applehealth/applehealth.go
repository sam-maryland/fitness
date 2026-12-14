// Package applehealth converts the Health app's "Export All Health Data"
// archive (export.zip / export.xml) into a canonical model.Batch.
//
// export.xml is often several GB, mostly per-second heart-rate samples we do
// not need. Apple writes one element per line, so we scan lines and only
// XML-decode the ones whose type we keep. That is far faster than running
// every token through encoding/xml.
package applehealth

import (
	"archive/zip"
	"bufio"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sam-maryland/fitness/internal/model"
)

const timeLayout = "2006-01-02 15:04:05 -0700"

// Options control the import.
type Options struct {
	Since time.Time      // ignore data before this (zero = everything)
	Loc   *time.Location // local zone for calendar dates (default time.Local)
}

// ImportFile reads export.zip or export.xml from disk.
func ImportFile(path string, opt Options) (model.Batch, Stats, error) {
	if strings.HasSuffix(strings.ToLower(path), ".zip") {
		zr, err := zip.OpenReader(path)
		if err != nil {
			return model.Batch{}, Stats{}, err
		}
		defer zr.Close()
		for _, f := range zr.File {
			if strings.HasSuffix(f.Name, "/export.xml") || f.Name == "export.xml" {
				rc, err := f.Open()
				if err != nil {
					return model.Batch{}, Stats{}, err
				}
				defer rc.Close()
				return Import(rc, opt)
			}
		}
		return model.Batch{}, Stats{}, fmt.Errorf("no export.xml inside %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return model.Batch{}, Stats{}, err
	}
	defer f.Close()
	return Import(f, opt)
}

// Stats reports what was read, for a sanity check after a backfill.
type Stats struct {
	LinesScanned   int `json:"lines_scanned"`
	RecordsKept    int `json:"records_kept"`
	Workouts       int `json:"workouts"`
	MetricDays     int `json:"metric_days"`
	SleepNights    int `json:"sleep_nights"`
	UnparsedLines  int `json:"unparsed_lines"`
	SkippedWorkout int `json:"skipped_workouts"`
}

// how each kept quantity type aggregates into one value per day.
type aggKind int

const (
	aggMean      aggKind = iota // HRV, respiratory rate
	aggLast                     // VO2 max, body mass, resting HR
	aggSumMaxSrc                // steps, active energy: sum per source, then max across sources (avoids iPhone+Watch double count)
)

type quantity struct {
	metric string
	agg    aggKind
	conv   func(v float64, unit string) (float64, bool)
}

var quantities = map[string]quantity{
	"HKQuantityTypeIdentifierRestingHeartRate":              {model.MetricRestingHR, aggLast, ident("count/min")},
	"HKQuantityTypeIdentifierHeartRateVariabilitySDNN":      {model.MetricHRV, aggMean, ident("ms")},
	"HKQuantityTypeIdentifierVO2Max":                        {model.MetricVO2Max, aggLast, ident("mL/min·kg")},
	"HKQuantityTypeIdentifierRespiratoryRate":               {model.MetricRespiratory, aggMean, ident("count/min")},
	"HKQuantityTypeIdentifierAppleSleepingWristTemperature": {model.MetricWristTemp, aggLast, toCelsius},
	"HKQuantityTypeIdentifierBodyMass":                      {model.MetricBodyMass, aggLast, toKg},
	"HKQuantityTypeIdentifierStepCount":                     {model.MetricSteps, aggSumMaxSrc, ident("count")},
	"HKQuantityTypeIdentifierActiveEnergyBurned":            {model.MetricActiveEnergy, aggSumMaxSrc, toKcal},
	"HKQuantityTypeIdentifierHeartRateRecoveryOneMinute":    {model.MetricCardioRecovery, aggMean, ident("count/min")},
}

const sleepType = "HKCategoryTypeIdentifierSleepAnalysis"

var activityTypes = map[string]string{
	"HKWorkoutActivityTypeCycling":                       model.TypeCycling,
	"HKWorkoutActivityTypeHandCycling":                   model.TypeCycling,
	"HKWorkoutActivityTypeRunning":                       model.TypeRunning,
	"HKWorkoutActivityTypeWalking":                       model.TypeWalking,
	"HKWorkoutActivityTypeTraditionalStrengthTraining":   model.TypeStrength,
	"HKWorkoutActivityTypeFunctionalStrengthTraining":    model.TypeStrength,
	"HKWorkoutActivityTypeHighIntensityIntervalTraining": model.TypeHIIT,
	"HKWorkoutActivityTypeMixedCardio":                   model.TypeHIIT,
	"HKWorkoutActivityTypeCrossTraining":                 model.TypeHIIT,
	"HKWorkoutActivityTypeCoreTraining":                  model.TypeCore,
	"HKWorkoutActivityTypeYoga":                          model.TypeYoga,
	"HKWorkoutActivityTypePilates":                       model.TypeYoga,
	"HKWorkoutActivityTypeFlexibility":                   model.TypeMobility,
	"HKWorkoutActivityTypeCooldown":                      model.TypeMobility,
	"HKWorkoutActivityTypeMindAndBody":                   model.TypeMobility,
	"HKWorkoutActivityTypeRowing":                        model.TypeRowing,
	"HKWorkoutActivityTypeHiking":                        model.TypeHiking,
	"HKWorkoutActivityTypeGolf":                          model.TypeGolf,
	"HKWorkoutActivityTypeTennis":                        model.TypeRacquet,
	"HKWorkoutActivityTypePickleball":                    model.TypeRacquet,
	"HKWorkoutActivityTypeTableTennis":                   model.TypeRacquet,
	"HKWorkoutActivityTypeBadminton":                     model.TypeRacquet,
	"HKWorkoutActivityTypeRacquetball":                   model.TypeRacquet,
	"HKWorkoutActivityTypeSquash":                        model.TypeRacquet,
	"HKWorkoutActivityTypePaddleSports":                  model.TypeRowing,
	"HKWorkoutActivityTypePreparationAndRecovery":        model.TypeMobility,
	"HKWorkoutActivityTypeElliptical":                    model.TypeHIIT,
	"HKWorkoutActivityTypeStairClimbing":                 model.TypeHIIT,
}

type xmlRecord struct {
	Type       string `xml:"type,attr"`
	Unit       string `xml:"unit,attr"`
	Value      string `xml:"value,attr"`
	SourceName string `xml:"sourceName,attr"`
	StartDate  string `xml:"startDate,attr"`
	EndDate    string `xml:"endDate,attr"`
}

type xmlWorkout struct {
	ActivityType      string `xml:"workoutActivityType,attr"`
	Duration          string `xml:"duration,attr"`
	DurationUnit      string `xml:"durationUnit,attr"`
	TotalDistance     string `xml:"totalDistance,attr"`
	TotalDistanceUnit string `xml:"totalDistanceUnit,attr"`
	TotalEnergy       string `xml:"totalEnergyBurned,attr"`
	TotalEnergyUnit   string `xml:"totalEnergyBurnedUnit,attr"`
	SourceName        string `xml:"sourceName,attr"`
	StartDate         string `xml:"startDate,attr"`
	EndDate           string `xml:"endDate,attr"`
	Metadata          []struct {
		Key   string `xml:"key,attr"`
		Value string `xml:"value,attr"`
	} `xml:"MetadataEntry"`
	Stats []struct {
		Type    string `xml:"type,attr"`
		Average string `xml:"average,attr"`
		Maximum string `xml:"maximum,attr"`
		Sum     string `xml:"sum,attr"`
		Unit    string `xml:"unit,attr"`
	} `xml:"WorkoutStatistics"`
}

type sleepSeg struct {
	start, end time.Time
	stage      string
}

// Import streams an export.xml.
func Import(r io.Reader, opt Options) (model.Batch, Stats, error) {
	if opt.Loc == nil {
		opt.Loc = time.Local
	}
	var st Stats
	// date -> metric -> source -> values
	daily := map[string]map[string]map[string][]float64{}
	sleepBySrc := map[string][]sleepSeg{}
	var workouts []model.Workout

	wantType := map[string]bool{sleepType: true}
	for k := range quantities {
		wantType[k] = true
	}

	br := bufio.NewReaderSize(r, 1<<20)
	var wbuf strings.Builder
	inWorkout := false
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			st.LinesScanned++
			trim := strings.TrimSpace(line)
			switch {
			case inWorkout:
				wbuf.WriteString(trim)
				if strings.HasPrefix(trim, "</Workout>") {
					inWorkout = false
					if w, ok := parseWorkout(wbuf.String(), opt); ok {
						workouts = append(workouts, w)
					} else {
						st.SkippedWorkout++
					}
					wbuf.Reset()
				}
			case strings.HasPrefix(trim, "<Workout "):
				wbuf.Reset()
				wbuf.WriteString(trim)
				if strings.HasSuffix(trim, "/>") {
					if w, ok := parseWorkout(trim, opt); ok {
						workouts = append(workouts, w)
					} else {
						st.SkippedWorkout++
					}
				} else {
					inWorkout = true
				}
			case strings.HasPrefix(trim, "<Record "):
				t := attr(trim, "type")
				if !wantType[t] {
					continue
				}
				if !strings.HasSuffix(trim, "/>") {
					// Records with metadata children span lines; we only need the attributes.
					trim = strings.TrimSuffix(trim, ">") + "/>"
				}
				var rec xmlRecord
				if xml.Unmarshal([]byte(trim), &rec) != nil {
					st.UnparsedLines++
					continue
				}
				start, e1 := time.Parse(timeLayout, rec.StartDate)
				end, e2 := time.Parse(timeLayout, rec.EndDate)
				if e1 != nil || e2 != nil {
					st.UnparsedLines++
					continue
				}
				if !opt.Since.IsZero() && end.Before(opt.Since) {
					continue
				}
				st.RecordsKept++
				if t == sleepType {
					sleepBySrc[rec.SourceName] = append(sleepBySrc[rec.SourceName],
						sleepSeg{start.In(opt.Loc), end.In(opt.Loc), rec.Value})
					continue
				}
				q := quantities[t]
				v, err := strconv.ParseFloat(rec.Value, 64)
				if err != nil {
					st.UnparsedLines++
					continue
				}
				v, ok := q.conv(v, rec.Unit)
				if !ok {
					st.UnparsedLines++
					continue
				}
				var date string
				switch q.metric {
				case model.MetricWristTemp:
					date = nightKey(end.In(opt.Loc)) // measured overnight; belongs to the wake date
				case model.MetricSteps, model.MetricActiveEnergy:
					date = end.In(opt.Loc).Format(model.DateLayout)
				default:
					date = start.In(opt.Loc).Format(model.DateLayout)
				}
				if daily[date] == nil {
					daily[date] = map[string]map[string][]float64{}
				}
				if daily[date][q.metric] == nil {
					daily[date][q.metric] = map[string][]float64{}
				}
				daily[date][q.metric][rec.SourceName] = append(daily[date][q.metric][rec.SourceName], v)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return model.Batch{}, st, err
		}
	}

	b := model.Batch{SchemaVersion: model.SchemaVersion, Source: "apple-health-export"}
	for _, w := range workouts {
		if !opt.Since.IsZero() && w.End.Before(opt.Since) {
			continue
		}
		b.Workouts = append(b.Workouts, w)
	}
	b.Metrics = aggregateDaily(daily)
	b.Sleep = aggregateSleep(sleepBySrc)
	st.Workouts, st.SleepNights = len(b.Workouts), len(b.Sleep)
	days := map[string]bool{}
	for _, m := range b.Metrics {
		days[m.Date] = true
	}
	st.MetricDays = len(days)
	return b, st, nil
}

func parseWorkout(s string, opt Options) (model.Workout, bool) {
	var xw xmlWorkout
	if err := xml.Unmarshal([]byte(s), &xw); err != nil {
		return model.Workout{}, false
	}
	start, e1 := time.Parse(timeLayout, xw.StartDate)
	end, e2 := time.Parse(timeLayout, xw.EndDate)
	if e1 != nil || e2 != nil || !end.After(start) {
		return model.Workout{}, false
	}
	typ, ok := activityTypes[xw.ActivityType]
	if !ok {
		typ = model.TypeOther
	}
	w := model.Workout{
		Type: typ, Start: start, End: end, SourceName: xw.SourceName,
	}
	if d, err := strconv.ParseFloat(xw.Duration, 64); err == nil {
		switch xw.DurationUnit {
		case "min":
			w.DurationSec = d * 60
		case "hr":
			w.DurationSec = d * 3600
		case "s", "sec":
			w.DurationSec = d
		}
	}
	if w.DurationSec <= 0 || w.DurationSec > end.Sub(start).Seconds()+60 {
		w.DurationSec = end.Sub(start).Seconds()
	}
	// Newer exports: per-type WorkoutStatistics children.
	for _, s := range xw.Stats {
		switch {
		case s.Type == "HKQuantityTypeIdentifierHeartRate":
			w.AvgHR = ptr(parseF(s.Average))
			w.MaxHR = ptr(parseF(s.Maximum))
		case s.Type == "HKQuantityTypeIdentifierActiveEnergyBurned":
			if v, ok := toKcal(parseF(s.Sum), s.Unit); ok && v > 0 {
				w.EnergyKcal = &v
			}
		case strings.HasPrefix(s.Type, "HKQuantityTypeIdentifierDistance"):
			if v, ok := toMeters(parseF(s.Sum), s.Unit); ok && v > 0 {
				w.DistanceM = &v
			}
		}
	}
	// Older exports: totals as attributes.
	if w.DistanceM == nil && xw.TotalDistance != "" {
		if v, ok := toMeters(parseF(xw.TotalDistance), xw.TotalDistanceUnit); ok && v > 0 {
			w.DistanceM = &v
		}
	}
	if w.EnergyKcal == nil && xw.TotalEnergy != "" {
		if v, ok := toKcal(parseF(xw.TotalEnergy), xw.TotalEnergyUnit); ok && v > 0 {
			w.EnergyKcal = &v
		}
	}
	for _, m := range xw.Metadata {
		if m.Key == "HKIndoorWorkout" {
			in := m.Value == "1"
			w.Indoor = &in
		}
	}
	if w.AvgHR != nil && *w.AvgHR == 0 {
		w.AvgHR = nil
	}
	if w.MaxHR != nil && *w.MaxHR == 0 {
		w.MaxHR = nil
	}
	w.ID = model.DeriveWorkoutID(w)
	return w, true
}

func aggregateDaily(daily map[string]map[string]map[string][]float64) []model.DailyMetric {
	var out []model.DailyMetric
	aggOf := map[string]aggKind{}
	for _, q := range quantities {
		aggOf[q.metric] = q.agg
	}
	for date, metrics := range daily {
		for metric, bySrc := range metrics {
			var v float64
			switch aggOf[metric] {
			case aggSumMaxSrc:
				for _, vals := range bySrc {
					s := 0.0
					for _, x := range vals {
						s += x
					}
					v = math.Max(v, s)
				}
			case aggMean:
				var s float64
				var n int
				for _, vals := range bySrc {
					for _, x := range vals {
						s += x
						n++
					}
				}
				v = s / float64(n)
			case aggLast:
				// Source order is not meaningful; take the mean of each source's last value.
				var s float64
				for _, vals := range bySrc {
					s += vals[len(vals)-1]
				}
				v = s / float64(len(bySrc))
			}
			out = append(out, model.DailyMetric{Date: date, Metric: metric, Value: round(v, 2)})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		return out[i].Metric < out[j].Metric
	})
	return out
}

// nightKey assigns a sleep segment to the date you woke up. Shifting by 6h
// keeps segments that end just after midnight with the same night and puts
// an afternoon nap on that day.
func nightKey(end time.Time) string {
	return end.Add(6 * time.Hour).Format(model.DateLayout)
}

// aggregateSleep builds one night per date. Multiple sources (Watch, iPhone,
// a sleep app) often record the same night, and summing them would double
// count, so each night uses the single source with the best data: staged
// sleep beats unstaged, then the most time asleep.
func aggregateSleep(bySrc map[string][]sleepSeg) []model.SleepNight {
	type cand struct {
		n      model.SleepNight
		staged bool
	}
	best := map[string]cand{}
	for _, segs := range bySrc {
		nights := map[string]*cand{}
		for _, sg := range segs {
			key := nightKey(sg.end)
			c := nights[key]
			if c == nil {
				c = &cand{n: model.SleepNight{Date: key, Start: sg.start, End: sg.end}}
				nights[key] = c
			}
			if sg.start.Before(c.n.Start) {
				c.n.Start = sg.start
			}
			if sg.end.After(c.n.End) {
				c.n.End = sg.end
			}
			d := sg.end.Sub(sg.start).Seconds()
			switch sg.stage {
			case "HKCategoryValueSleepAnalysisInBed":
				c.n.InBedSec += d
			case "HKCategoryValueSleepAnalysisAwake":
				c.n.AwakeSec += d
			case "HKCategoryValueSleepAnalysisAsleepCore":
				c.n.CoreSec += d
				c.n.AsleepSec += d
				c.staged = true
			case "HKCategoryValueSleepAnalysisAsleepDeep":
				c.n.DeepSec += d
				c.n.AsleepSec += d
				c.staged = true
			case "HKCategoryValueSleepAnalysisAsleepREM":
				c.n.REMSec += d
				c.n.AsleepSec += d
				c.staged = true
			case "HKCategoryValueSleepAnalysisAsleepUnspecified", "HKCategoryValueSleepAnalysisAsleep":
				c.n.AsleepSec += d
			}
		}
		for key, c := range nights {
			if c.n.AsleepSec <= 0 {
				continue
			}
			cur, ok := best[key]
			if !ok || (c.staged && !cur.staged) || (c.staged == cur.staged && c.n.AsleepSec > cur.n.AsleepSec) {
				best[key] = *c
			}
		}
	}
	out := make([]model.SleepNight, 0, len(best))
	for _, c := range best {
		out = append(out, c.n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

// attr pulls one attribute value out of a raw element line without a full parse.
func attr(line, name string) string {
	key := " " + name + `="`
	i := strings.Index(line, key)
	if i < 0 {
		return ""
	}
	rest := line[i+len(key):]
	j := strings.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return rest[:j]
}

func ident(unit string) func(float64, string) (float64, bool) {
	return func(v float64, u string) (float64, bool) { return v, true }
}

func toCelsius(v float64, unit string) (float64, bool) {
	switch unit {
	case "degC":
		return v, true
	case "degF":
		return (v - 32) * 5 / 9, true
	}
	return 0, false
}

func toKg(v float64, unit string) (float64, bool) {
	switch unit {
	case "kg":
		return v, true
	case "lb":
		return v * 0.45359237, true
	case "g":
		return v / 1000, true
	}
	return 0, false
}

func toKcal(v float64, unit string) (float64, bool) {
	switch unit {
	case "kcal", "Cal":
		return v, true
	case "kJ":
		return v / 4.184, true
	}
	return 0, false
}

func toMeters(v float64, unit string) (float64, bool) {
	switch unit {
	case "m":
		return v, true
	case "km":
		return v * 1000, true
	case "mi":
		return v * 1609.344, true
	case "yd":
		return v * 0.9144, true
	}
	return 0, false
}

func parseF(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func ptr(v float64) *float64 { return &v }

func round(v float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(v*p) / p
}
