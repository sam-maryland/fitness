// Package model defines the canonical data contract. Every inbound adapter
// converts to these types and every outbound interface speaks them.
// Nothing in here knows about any agent, app or vendor.
package model

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// SchemaVersion is bumped on breaking changes to Batch.
const SchemaVersion = 1

// DateLayout is the canonical calendar-date format (local date).
const DateLayout = "2006-01-02"

// Workout types, normalized across sources.
const (
	TypeCycling  = "cycling"
	TypeRunning  = "running"
	TypeWalking  = "walking"
	TypeStrength = "strength"
	TypeHIIT     = "hiit"
	TypeCore     = "core"
	TypeYoga     = "yoga"
	TypeMobility = "mobility"
	TypeRowing   = "rowing"
	TypeHiking   = "hiking"
	TypeGolf     = "golf"
	TypeRacquet  = "racquet" // tennis, pickleball, padel, squash, badminton
	TypeOther    = "other"
)

// WorkoutTypes lists every valid normalized type.
var WorkoutTypes = []string{TypeCycling, TypeRunning, TypeWalking, TypeStrength, TypeHIIT,
	TypeCore, TypeYoga, TypeMobility, TypeRowing, TypeHiking, TypeGolf, TypeRacquet, TypeOther}

// NonTrainingTypes are logged and shown, but excluded from training-load
// calculations: a four-hour golf round or a long dog walk is activity, not a
// training stimulus, and counting it would make readiness flag overreaching.
var NonTrainingTypes = map[string]bool{TypeGolf: true, TypeWalking: true, TypeMobility: true}

// Daily metric names. Units are fixed per metric (see MetricUnits).
const (
	MetricRestingHR      = "resting_hr"
	MetricHRV            = "hrv_sdnn"
	MetricVO2Max         = "vo2max"
	MetricRespiratory    = "respiratory_rate"
	MetricWristTemp      = "wrist_temp"
	MetricBodyMass       = "body_mass"
	MetricSteps          = "steps"
	MetricActiveEnergy   = "active_energy"
	MetricCardioRecovery = "cardio_recovery"
)

// MetricUnits is the single unit each metric is stored in.
var MetricUnits = map[string]string{
	MetricRestingHR:      "bpm",
	MetricHRV:            "ms",
	MetricVO2Max:         "ml/kg/min",
	MetricRespiratory:    "breaths/min",
	MetricWristTemp:      "degC",
	MetricBodyMass:       "kg",
	MetricSteps:          "count",
	MetricActiveEnergy:   "kcal",
	MetricCardioRecovery: "bpm",
}

// Batch is the unit of ingestion: what any source (an agent reading
// Apple Health, an export file, a future device) hands to `workout ingest`.
type Batch struct {
	SchemaVersion int           `json:"schema_version"`
	Source        string        `json:"source,omitempty"` // free text, e.g. "apple-health"
	Workouts      []Workout     `json:"workouts,omitempty"`
	Metrics       []DailyMetric `json:"metrics,omitempty"`
	Sleep         []SleepNight  `json:"sleep,omitempty"`
	Strength      []StrengthSet `json:"strength,omitempty"`
}

// Workout is one completed session.
type Workout struct {
	ID          string    `json:"id,omitempty"` // derived from source+type+start+end when empty
	Type        string    `json:"type"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	DurationSec float64   `json:"duration_sec"`
	DistanceM   *float64  `json:"distance_m,omitempty"`
	EnergyKcal  *float64  `json:"energy_kcal,omitempty"`
	AvgHR       *float64  `json:"avg_hr,omitempty"`
	MaxHR       *float64  `json:"max_hr,omitempty"`
	Indoor      *bool     `json:"indoor,omitempty"`
	SourceName  string    `json:"source_name,omitempty"` // app/device that recorded it, e.g. "Peloton"
	Title       string    `json:"title,omitempty"`       // optional class name or note
}

// DailyMetric is one value per metric per local date.
type DailyMetric struct {
	Date   string  `json:"date"`
	Metric string  `json:"metric"`
	Value  float64 `json:"value"`
}

// SleepNight is one night of sleep, keyed by the local date you woke up.
type SleepNight struct {
	Date      string    `json:"date"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	AsleepSec float64   `json:"asleep_sec"`
	InBedSec  float64   `json:"in_bed_sec,omitempty"`
	CoreSec   float64   `json:"core_sec,omitempty"`
	DeepSec   float64   `json:"deep_sec,omitempty"`
	REMSec    float64   `json:"rem_sec,omitempty"`
	AwakeSec  float64   `json:"awake_sec,omitempty"`
}

// StrengthSet is one logged working set.
type StrengthSet struct {
	ID       string   `json:"id,omitempty"`
	Date     string   `json:"date"`
	Exercise string   `json:"exercise"`
	SetNo    int      `json:"set_no"`
	Reps     int      `json:"reps"`
	WeightLb float64  `json:"weight_lb"`
	RPE      *float64 `json:"rpe,omitempty"`
}

// Plan is a weekly template that applies from EffectiveFrom until replaced.
type Plan struct {
	Name          string     `json:"name"`
	EffectiveFrom string     `json:"effective_from"`
	Items         []PlanItem `json:"items"`
	Notes         string     `json:"notes,omitempty"`
}

// PlanItem is one planned session in the weekly template.
type PlanItem struct {
	Day       string `json:"day,omitempty"` // mon..sun, or empty for "any day this week"
	Type      string `json:"type"`
	Minutes   int    `json:"minutes,omitempty"`
	Intensity string `json:"intensity,omitempty"` // easy | z2 | tempo | intervals | long | heavy
	Note      string `json:"note,omitempty"`
}

// HardIntensities are sessions readiness may downgrade.
var HardIntensities = map[string]bool{"tempo": true, "intervals": true, "heavy": true, "long": true}

// Lift holds progression settings for one exercise.
type Lift struct {
	Exercise    string  `json:"exercise"`
	Sets        int     `json:"sets"`
	RepLow      int     `json:"rep_low"`
	RepHigh     int     `json:"rep_high"`
	IncrementLb float64 `json:"increment_lb"`
}

// DefaultLift is used for exercises with no explicit settings.
func DefaultLift(ex string) Lift {
	return Lift{Exercise: ex, Sets: 3, RepLow: 8, RepHigh: 12, IncrementLb: 5}
}

// NormalizeExercise lowercases and collapses whitespace so "Bench  Press" == "bench press".
func NormalizeExercise(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// DeriveWorkoutID gives a stable ID so re-imports and overlapping pulls dedupe.
func DeriveWorkoutID(w Workout) string {
	return hashID("w", strings.ToLower(w.SourceName), w.Type,
		w.Start.UTC().Format(time.RFC3339), w.End.UTC().Format(time.RFC3339))
}

// DeriveSetID gives a stable ID for a strength set.
func DeriveSetID(s StrengthSet) string {
	return hashID("s", s.Date, NormalizeExercise(s.Exercise), fmt.Sprint(s.SetNo))
}

func hashID(prefix string, parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return prefix + "_" + hex.EncodeToString(h[:8])
}

// Weekdays in ISO order (Monday first).
var Weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// WeekdayKey maps time.Weekday to the plan day key.
func WeekdayKey(d time.Weekday) string {
	return Weekdays[(int(d)+6)%7]
}

// WeekStart returns the Monday of the week containing t (local midnight).
func WeekStart(t time.Time) time.Time {
	t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	return t.AddDate(0, 0, -((int(t.Weekday()) + 6) % 7))
}
