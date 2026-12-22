package mcp

import (
	"encoding/json"
	"fmt"

	"github.com/sam-maryland/fitness/internal/app"
	"github.com/sam-maryland/fitness/internal/model"
)

// Tool is one MCP tool: a schema plus a handler over the app.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	handler     func(a *app.App, args json.RawMessage) (any, error)
}

func obj(props string, required ...string) json.RawMessage {
	req, _ := json.Marshal(required)
	if required == nil {
		req = []byte("[]")
	}
	return json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{%s},"required":%s,"additionalProperties":false}`, props, req))
}

const dateProp = `"date":{"type":"string","description":"YYYY-MM-DD, 'today' or 'yesterday'. Defaults to today."}`

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	if len(raw) == 0 || string(raw) == "null" {
		return v, nil
	}
	err := json.Unmarshal(raw, &v)
	if err != nil {
		err = fmt.Errorf("invalid arguments: %w", err)
	}
	return v, err
}

type dateArg struct {
	Date string `json:"date"`
}

// Tools is the full tool set. Descriptions are written for an agent that has
// never seen this project: they say when to call the tool, not just what it does.
func Tools() []Tool {
	return []Tool{
		{
			Name:        "today",
			Description: "Start here for 'what should I do today?'. Returns today's planned sessions, workouts already done today, readiness (green/yellow/red with the reason for each signal, including acute HRV/resting-HR changes and respiratory rate), and concrete advice that downgrades hard sessions when recovery is poor.",
			InputSchema: obj(dateProp),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				d, err := decode[dateArg](raw)
				if err != nil {
					return nil, err
				}
				return a.Today(d.Date)
			},
		},
		{
			Name:        "week",
			Description: "Plan vs actual for the week (Mon-Sun) containing date: each planned session marked done/missed/today/upcoming with the matching workout, unplanned workouts, minutes by type, and adherence % over sessions due so far.",
			InputSchema: obj(dateProp),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				d, err := decode[dateArg](raw)
				if err != nil {
					return nil, err
				}
				return a.Week(d.Date)
			},
		},
		{
			Name:        "readiness",
			Description: "Recovery score for a date from HRV and resting HR (7-day trend plus a 1–2 day acute check vs 30-day personal baseline), last night's sleep, overnight respiratory rate vs 30-day baseline (elevated rate can mean illness or poor recovery), overnight wrist temperature, and training load (7-day vs prior 4 weeks). A sudden HRV drop or resting HR spike flags even when the 7-day average still looks fine. Signals without enough data are 'unknown' and do not count against readiness.",
			InputSchema: obj(dateProp),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				d, err := decode[dateArg](raw)
				if err != nil {
					return nil, err
				}
				return a.Readiness(d.Date)
			},
		},
		{
			Name:        "trend",
			Description: "Weekly series and least-squares slope for a metric. Metrics: resting_hr, hrv_sdnn, vo2max, respiratory_rate, wrist_temp, body_mass, steps, active_energy, cardio_recovery, sleep_hours, volume_minutes, sessions, or minutes:<type> (e.g. minutes:strength). Use it to answer 'am I improving?'.",
			InputSchema: obj(`"metric":{"type":"string"},"weeks":{"type":"integer","minimum":2,"maximum":104,"description":"Default 12."}`, "metric"),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				v, err := decode[struct {
					Metric string `json:"metric"`
					Weeks  int    `json:"weeks"`
				}](raw)
				if err != nil {
					return nil, err
				}
				if v.Weeks == 0 {
					v.Weeks = 12
				}
				return a.Trend(v.Metric, v.Weeks)
			},
		},
		{
			Name:        "history",
			Description: "Workouts between two dates inclusive, deduplicated across sources (a ride logged by both Peloton and the Watch appears once).",
			InputSchema: obj(`"from":{"type":"string","description":"YYYY-MM-DD"},"to":{"type":"string","description":"YYYY-MM-DD, default today"}`, "from"),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				v, err := decode[struct{ From, To string }](raw)
				if err != nil {
					return nil, err
				}
				return a.History(v.From, v.To)
			},
		},
		{
			Name:        "plan_get",
			Description: "The weekly training template in effect on a date. Returns null when no plan has been set.",
			InputSchema: obj(dateProp),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				d, err := decode[dateArg](raw)
				if err != nil {
					return nil, err
				}
				return a.CurrentPlan(d.Date)
			},
		},
		{
			Name: "plan_set",
			Description: "Store a weekly template, effective from a date (default: this Monday) until replaced. Old plans are kept so past weeks are judged against the plan that applied then. " +
				"Items with a day are fixed to that weekday; items without a day can be done any day that week. Intensity is one of easy, z2, tempo, intervals, long, heavy.",
			InputSchema: obj(`"plan":{"type":"object","required":["name","items"],"properties":{"name":{"type":"string"},"effective_from":{"type":"string"},"notes":{"type":"string"},"items":{"type":"array","items":{"type":"object","required":["type"],"properties":{"day":{"enum":["mon","tue","wed","thu","fri","sat","sun",""]},"type":{"type":"string"},"minutes":{"type":"integer"},"intensity":{"enum":["easy","z2","tempo","intervals","long","heavy",""]},"note":{"type":"string"}}}}}}`, "plan"),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				v, err := decode[struct {
					Plan model.Plan `json:"plan"`
				}](raw)
				if err != nil {
					return nil, err
				}
				return a.SetPlan(v.Plan)
			},
		},
		{
			Name:        "lift_log",
			Description: `Log one exercise's working sets for a date, then get the next prescription. Shorthand: "squat 3x8@185", "bench press 8,8,7@135", "deadlift 1x5@225 rpe8"; weight in lb, 0 for bodyweight. Re-logging the same exercise and date replaces the earlier entry. Call once per exercise.`,
			InputSchema: obj(`"text":{"type":"string"},`+dateProp, "text"),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				v, err := decode[struct{ Text, Date string }](raw)
				if err != nil {
					return nil, err
				}
				return a.LogLift(v.Date, v.Text)
			},
		},
		{
			Name:        "lift_next",
			Description: "Next session's weight and rep target for an exercise using double progression: add weight once every set reaches the top of the rep range, deload ~10% after two sessions below the bottom, otherwise repeat and add reps. Returns the rule applied and why.",
			InputSchema: obj(`"exercise":{"type":"string"}`, "exercise"),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				v, err := decode[struct{ Exercise string }](raw)
				if err != nil {
					return nil, err
				}
				return a.NextLift(v.Exercise)
			},
		},
		{
			Name:        "lift_configure",
			Description: "Set an exercise's working sets, rep range and weight increment (defaults: 3 sets of 8-12, +5 lb).",
			InputSchema: obj(`"exercise":{"type":"string"},"sets":{"type":"integer"},"rep_low":{"type":"integer"},"rep_high":{"type":"integer"},"increment_lb":{"type":"number"}`, "exercise", "sets", "rep_low", "rep_high", "increment_lb"),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				v, err := decode[model.Lift](raw)
				if err != nil {
					return nil, err
				}
				return a.ConfigureLift(v)
			},
		},
		{
			Name:        "ingest",
			Description: "Store health and workout data. Pass a batch matching the `schema` tool's JSON Schema. Each record is validated (types, units, plausible ranges); bad records come back in `rejected` with a reason and the rest are stored. Idempotent, so overlapping pulls (e.g. the last 48 hours every morning) are safe. Never estimate or invent values: omit fields you do not have.",
			InputSchema: obj(`"batch":{"type":"object","description":"See the schema tool."}`, "batch"),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				v, err := decode[struct {
					Batch model.Batch `json:"batch"`
				}](raw)
				if err != nil {
					return nil, err
				}
				return a.Ingest(v.Batch)
			},
		},
		{
			Name:        "schema",
			Description: "JSON Schema of the ingest batch, with units for every metric. Read this before calling ingest.",
			InputSchema: obj(""),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				return json.RawMessage(model.BatchSchema), nil
			},
		},
		{
			Name:        "status",
			Description: "Record counts, date range, latest metric and sleep dates, and a warning when no new health data has arrived for 2 days (the sync has probably stopped).",
			InputSchema: obj(""),
			handler: func(a *app.App, raw json.RawMessage) (any, error) {
				return a.Status()
			},
		},
	}
}
