// Package store defines persistence. The app talks to the Store interface;
// sqlite.go is the real implementation and mem.go backs the tests.
package store

import (
	"time"

	"github.com/sam-maryland/fitness/internal/model"
)

// UpsertResult counts what an upsert changed.
type UpsertResult struct {
	Inserted int `json:"inserted"`
	Updated  int `json:"updated"`
}

// Counts summarizes what is stored.
type Counts struct {
	Workouts     int    `json:"workouts"`
	MetricRows   int    `json:"metric_rows"`
	SleepNights  int    `json:"sleep_nights"`
	StrengthSets int    `json:"strength_sets"`
	Plans        int    `json:"plans"`
	FirstDate    string `json:"first_date,omitempty"`
	LastDate     string `json:"last_date,omitempty"`
}

// Store is everything the app needs from persistence. All upserts are
// idempotent: writing the same record twice leaves one row.
type Store interface {
	UpsertWorkouts([]model.Workout) (UpsertResult, error)
	UpsertMetrics([]model.DailyMetric) (UpsertResult, error)
	UpsertSleep([]model.SleepNight) (UpsertResult, error)
	UpsertSets([]model.StrengthSet) (UpsertResult, error)
	// ReplaceSets swaps all sets for one exercise on one date, so a corrected log fully replaces the old one.
	ReplaceSets(date, exercise string, sets []model.StrengthSet) error

	Workouts(from, to time.Time) ([]model.Workout, error) // start in [from, to)
	Metrics(fromDate, toDate string, metrics ...string) ([]model.DailyMetric, error)
	Sleep(fromDate, toDate string) ([]model.SleepNight, error)
	Sets(exercise, fromDate, toDate string) ([]model.StrengthSet, error) // exercise "" = all

	SavePlan(model.Plan) error
	PlanAt(date string) (*model.Plan, error) // latest plan with effective_from <= date
	Plans() ([]model.Plan, error)

	SaveLift(model.Lift) error
	Lift(exercise string) (*model.Lift, error)
	Lifts() ([]model.Lift, error)

	Counts() (Counts, error)
	Close() error
}
