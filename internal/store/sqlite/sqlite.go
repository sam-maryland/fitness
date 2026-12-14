// Package sqlite is the SQLite-backed store (pure Go driver, no cgo, so
// release binaries cross-compile cleanly).
package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/sam-maryland/fitness/internal/model"
	"github.com/sam-maryland/fitness/internal/store"
)

const utcLayout = "2006-01-02T15:04:05Z"

// migrations run in order; the index+1 is stored in PRAGMA user_version.
var migrations = []string{
	`CREATE TABLE workouts (
		id           TEXT PRIMARY KEY,
		type         TEXT NOT NULL,
		start_utc    TEXT NOT NULL,
		start_at     TEXT NOT NULL, -- RFC 3339 with the original offset
		end_at       TEXT NOT NULL,
		duration_sec REAL NOT NULL,
		distance_m   REAL,
		energy_kcal  REAL,
		avg_hr       REAL,
		max_hr       REAL,
		indoor       INTEGER,
		source_name  TEXT NOT NULL DEFAULT '',
		title        TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX workouts_start ON workouts(start_utc);
	CREATE TABLE metrics (
		date   TEXT NOT NULL,
		metric TEXT NOT NULL,
		value  REAL NOT NULL,
		PRIMARY KEY (date, metric)
	);
	CREATE TABLE sleep (
		date        TEXT PRIMARY KEY,
		start_at    TEXT NOT NULL,
		end_at      TEXT NOT NULL,
		asleep_sec  REAL NOT NULL,
		in_bed_sec  REAL NOT NULL DEFAULT 0,
		core_sec    REAL NOT NULL DEFAULT 0,
		deep_sec    REAL NOT NULL DEFAULT 0,
		rem_sec     REAL NOT NULL DEFAULT 0,
		awake_sec   REAL NOT NULL DEFAULT 0
	);
	CREATE TABLE strength_sets (
		id        TEXT PRIMARY KEY,
		date      TEXT NOT NULL,
		exercise  TEXT NOT NULL,
		set_no    INTEGER NOT NULL,
		reps      INTEGER NOT NULL,
		weight_lb REAL NOT NULL,
		rpe       REAL
	);
	CREATE INDEX strength_ex_date ON strength_sets(exercise, date);
	CREATE TABLE plans (
		effective_from TEXT PRIMARY KEY,
		body           TEXT NOT NULL -- JSON model.Plan
	);
	CREATE TABLE lifts (
		exercise     TEXT PRIMARY KEY,
		sets         INTEGER NOT NULL,
		rep_low      INTEGER NOT NULL,
		rep_high     INTEGER NOT NULL,
		increment_lb REAL NOT NULL
	);`,
}

// Store is the SQLite implementation of store.Store.
type Store struct{ db *sql.DB }

var _ store.Store = (*Store)(nil)

// Open opens (creating if needed) the database at path and migrates it.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // single writer; keeps SQLite simple and safe
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate() error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for i := v; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

// exists-then-upsert inside one transaction so we can report inserted vs updated.
func (s *Store) upsert(n int, exists func(*sql.Tx, int) (bool, error), write func(*sql.Tx, int) error) (store.UpsertResult, error) {
	var r store.UpsertResult
	tx, err := s.db.Begin()
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	for i := 0; i < n; i++ {
		ok, err := exists(tx, i)
		if err != nil {
			return r, err
		}
		if err := write(tx, i); err != nil {
			return r, err
		}
		if ok {
			r.Updated++
		} else {
			r.Inserted++
		}
	}
	return r, tx.Commit()
}

func rowExists(tx *sql.Tx, q string, args ...any) (bool, error) {
	var one int
	err := tx.QueryRow(q, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) UpsertWorkouts(ws []model.Workout) (store.UpsertResult, error) {
	return s.upsert(len(ws),
		func(tx *sql.Tx, i int) (bool, error) {
			return rowExists(tx, `SELECT 1 FROM workouts WHERE id = ?`, ws[i].ID)
		},
		func(tx *sql.Tx, i int) error {
			w := ws[i]
			var indoor any
			if w.Indoor != nil {
				indoor = boolInt(*w.Indoor)
			}
			_, err := tx.Exec(`INSERT INTO workouts (id,type,start_utc,start_at,end_at,duration_sec,distance_m,energy_kcal,avg_hr,max_hr,indoor,source_name,title)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
				ON CONFLICT(id) DO UPDATE SET type=excluded.type, start_utc=excluded.start_utc, start_at=excluded.start_at, end_at=excluded.end_at,
				duration_sec=excluded.duration_sec, distance_m=excluded.distance_m, energy_kcal=excluded.energy_kcal,
				avg_hr=excluded.avg_hr, max_hr=excluded.max_hr, indoor=excluded.indoor, source_name=excluded.source_name,
				title=CASE WHEN excluded.title <> '' THEN excluded.title ELSE workouts.title END`,
				w.ID, w.Type, w.Start.UTC().Format(utcLayout), w.Start.Format(time.RFC3339), w.End.Format(time.RFC3339),
				w.DurationSec, w.DistanceM, w.EnergyKcal, w.AvgHR, w.MaxHR, indoor, w.SourceName, w.Title)
			return err
		})
}

func (s *Store) UpsertMetrics(ms []model.DailyMetric) (store.UpsertResult, error) {
	return s.upsert(len(ms),
		func(tx *sql.Tx, i int) (bool, error) {
			return rowExists(tx, `SELECT 1 FROM metrics WHERE date = ? AND metric = ?`, ms[i].Date, ms[i].Metric)
		},
		func(tx *sql.Tx, i int) error {
			_, err := tx.Exec(`INSERT INTO metrics (date,metric,value) VALUES (?,?,?)
				ON CONFLICT(date,metric) DO UPDATE SET value=excluded.value`, ms[i].Date, ms[i].Metric, ms[i].Value)
			return err
		})
}

func (s *Store) UpsertSleep(ns []model.SleepNight) (store.UpsertResult, error) {
	return s.upsert(len(ns),
		func(tx *sql.Tx, i int) (bool, error) {
			return rowExists(tx, `SELECT 1 FROM sleep WHERE date = ?`, ns[i].Date)
		},
		func(tx *sql.Tx, i int) error {
			n := ns[i]
			_, err := tx.Exec(`INSERT INTO sleep (date,start_at,end_at,asleep_sec,in_bed_sec,core_sec,deep_sec,rem_sec,awake_sec)
				VALUES (?,?,?,?,?,?,?,?,?)
				ON CONFLICT(date) DO UPDATE SET start_at=excluded.start_at, end_at=excluded.end_at, asleep_sec=excluded.asleep_sec,
				in_bed_sec=excluded.in_bed_sec, core_sec=excluded.core_sec, deep_sec=excluded.deep_sec,
				rem_sec=excluded.rem_sec, awake_sec=excluded.awake_sec`,
				n.Date, fmtTime(n.Start), fmtTime(n.End), n.AsleepSec, n.InBedSec, n.CoreSec, n.DeepSec, n.REMSec, n.AwakeSec)
			return err
		})
}

func (s *Store) UpsertSets(ss []model.StrengthSet) (store.UpsertResult, error) {
	return s.upsert(len(ss),
		func(tx *sql.Tx, i int) (bool, error) {
			return rowExists(tx, `SELECT 1 FROM strength_sets WHERE id = ?`, ss[i].ID)
		},
		func(tx *sql.Tx, i int) error {
			x := ss[i]
			_, err := tx.Exec(`INSERT INTO strength_sets (id,date,exercise,set_no,reps,weight_lb,rpe) VALUES (?,?,?,?,?,?,?)
				ON CONFLICT(id) DO UPDATE SET reps=excluded.reps, weight_lb=excluded.weight_lb, rpe=excluded.rpe`,
				x.ID, x.Date, x.Exercise, x.SetNo, x.Reps, x.WeightLb, x.RPE)
			return err
		})
}

func (s *Store) ReplaceSets(date, exercise string, sets []model.StrengthSet) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM strength_sets WHERE date = ? AND exercise = ?`, date, exercise); err != nil {
		return err
	}
	for _, x := range sets {
		if _, err := tx.Exec(`INSERT INTO strength_sets (id,date,exercise,set_no,reps,weight_lb,rpe) VALUES (?,?,?,?,?,?,?)`,
			x.ID, x.Date, x.Exercise, x.SetNo, x.Reps, x.WeightLb, x.RPE); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Workouts(from, to time.Time) ([]model.Workout, error) {
	rows, err := s.db.Query(`SELECT id,type,start_at,end_at,duration_sec,distance_m,energy_kcal,avg_hr,max_hr,indoor,source_name,title
		FROM workouts WHERE start_utc >= ? AND start_utc < ? ORDER BY start_utc`,
		from.UTC().Format(utcLayout), to.UTC().Format(utcLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Workout
	for rows.Next() {
		var w model.Workout
		var start, end string
		var indoor sql.NullInt64
		if err := rows.Scan(&w.ID, &w.Type, &start, &end, &w.DurationSec, &w.DistanceM, &w.EnergyKcal,
			&w.AvgHR, &w.MaxHR, &indoor, &w.SourceName, &w.Title); err != nil {
			return nil, err
		}
		w.Start, _ = time.Parse(time.RFC3339, start)
		w.End, _ = time.Parse(time.RFC3339, end)
		if indoor.Valid {
			b := indoor.Int64 == 1
			w.Indoor = &b
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) Metrics(fromDate, toDate string, metrics ...string) ([]model.DailyMetric, error) {
	q := `SELECT date, metric, value FROM metrics WHERE date >= ? AND date <= ?`
	args := []any{fromDate, toDate}
	if len(metrics) > 0 {
		q += ` AND metric IN (?` + strings.Repeat(",?", len(metrics)-1) + `)`
		for _, m := range metrics {
			args = append(args, m)
		}
	}
	rows, err := s.db.Query(q+` ORDER BY date, metric`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.DailyMetric
	for rows.Next() {
		var m model.DailyMetric
		if err := rows.Scan(&m.Date, &m.Metric, &m.Value); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) Sleep(fromDate, toDate string) ([]model.SleepNight, error) {
	rows, err := s.db.Query(`SELECT date,start_at,end_at,asleep_sec,in_bed_sec,core_sec,deep_sec,rem_sec,awake_sec
		FROM sleep WHERE date >= ? AND date <= ? ORDER BY date`, fromDate, toDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.SleepNight
	for rows.Next() {
		var n model.SleepNight
		var start, end string
		if err := rows.Scan(&n.Date, &start, &end, &n.AsleepSec, &n.InBedSec, &n.CoreSec, &n.DeepSec, &n.REMSec, &n.AwakeSec); err != nil {
			return nil, err
		}
		n.Start, _ = time.Parse(time.RFC3339, start)
		n.End, _ = time.Parse(time.RFC3339, end)
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) Sets(exercise, fromDate, toDate string) ([]model.StrengthSet, error) {
	q := `SELECT id,date,exercise,set_no,reps,weight_lb,rpe FROM strength_sets WHERE date >= ? AND date <= ?`
	args := []any{fromDate, toDate}
	if exercise != "" {
		q += ` AND exercise = ?`
		args = append(args, exercise)
	}
	rows, err := s.db.Query(q+` ORDER BY date, exercise, set_no`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.StrengthSet
	for rows.Next() {
		var x model.StrengthSet
		if err := rows.Scan(&x.ID, &x.Date, &x.Exercise, &x.SetNo, &x.Reps, &x.WeightLb, &x.RPE); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) SavePlan(p model.Plan) error {
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO plans (effective_from, body) VALUES (?,?)
		ON CONFLICT(effective_from) DO UPDATE SET body=excluded.body`, p.EffectiveFrom, string(body))
	return err
}

func (s *Store) PlanAt(date string) (*model.Plan, error) {
	var body string
	err := s.db.QueryRow(`SELECT body FROM plans WHERE effective_from <= ? ORDER BY effective_from DESC LIMIT 1`, date).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p model.Plan
	return &p, json.Unmarshal([]byte(body), &p)
}

func (s *Store) Plans() ([]model.Plan, error) {
	rows, err := s.db.Query(`SELECT body FROM plans ORDER BY effective_from`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Plan
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var p model.Plan
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) SaveLift(l model.Lift) error {
	_, err := s.db.Exec(`INSERT INTO lifts (exercise,sets,rep_low,rep_high,increment_lb) VALUES (?,?,?,?,?)
		ON CONFLICT(exercise) DO UPDATE SET sets=excluded.sets, rep_low=excluded.rep_low, rep_high=excluded.rep_high, increment_lb=excluded.increment_lb`,
		l.Exercise, l.Sets, l.RepLow, l.RepHigh, l.IncrementLb)
	return err
}

func (s *Store) Lift(ex string) (*model.Lift, error) {
	var l model.Lift
	err := s.db.QueryRow(`SELECT exercise,sets,rep_low,rep_high,increment_lb FROM lifts WHERE exercise = ?`, ex).
		Scan(&l.Exercise, &l.Sets, &l.RepLow, &l.RepHigh, &l.IncrementLb)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &l, err
}

func (s *Store) Lifts() ([]model.Lift, error) {
	rows, err := s.db.Query(`SELECT exercise,sets,rep_low,rep_high,increment_lb FROM lifts ORDER BY exercise`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Lift
	for rows.Next() {
		var l model.Lift
		if err := rows.Scan(&l.Exercise, &l.Sets, &l.RepLow, &l.RepHigh, &l.IncrementLb); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) Counts() (store.Counts, error) {
	var c store.Counts
	var first, last sql.NullString
	err := s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM workouts), (SELECT COUNT(*) FROM metrics), (SELECT COUNT(*) FROM sleep),
		(SELECT COUNT(*) FROM strength_sets), (SELECT COUNT(*) FROM plans),
		(SELECT MIN(substr(start_at,1,10)) FROM workouts), (SELECT MAX(substr(start_at,1,10)) FROM workouts)`).
		Scan(&c.Workouts, &c.MetricRows, &c.SleepNights, &c.StrengthSets, &c.Plans, &first, &last)
	c.FirstDate, c.LastDate = first.String, last.String
	return c, err
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
