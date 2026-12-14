package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sam-maryland/fitness/internal/store"
)

type harness struct {
	t   *testing.T
	st  *store.Mem
	now time.Time
}

func newHarness(t *testing.T) *harness {
	ny, _ := time.LoadLocation("America/New_York")
	return &harness{t: t, st: store.NewMem(), now: time.Date(2026, 12, 14, 9, 0, 0, 0, ny)}
}

func (h *harness) run(stdin string, args ...string) (string, int) {
	var out, errb bytes.Buffer
	code := Main(append([]string{"--tz", "America/New_York"}, args...), Env{
		Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb,
		Getenv: func(string) string { return "" }, Version: "test",
		Now:  func() time.Time { return h.now },
		Open: func(string) (store.Store, error) { return nopClose{h.st}, nil },
	})
	if code != 0 {
		return errb.String(), code
	}
	return out.String(), code
}

func (h *harness) mustJSON(v any, stdin string, args ...string) {
	h.t.Helper()
	out, code := h.run(stdin, append(args, "--json")...)
	if code != 0 {
		h.t.Fatalf("%v exited %d: %s", args, code, out)
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		h.t.Fatalf("%v: bad JSON %v\n%s", args, err, out)
	}
}

// nopClose keeps the shared memory store alive across commands.
type nopClose struct{ *store.Mem }

func (nopClose) Close() error { return nil }

func batch() string {
	var ws, ms, ss []string
	// 5 weeks of rides + daily metrics + sleep, ending yesterday (Sun 12-13).
	start := time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 35; i++ {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		ms = append(ms, fmt.Sprintf(`{"date":%q,"metric":"hrv_sdnn","value":%d}`, d, 48+i%4),
			fmt.Sprintf(`{"date":%q,"metric":"resting_hr","value":53}`, d))
		ss = append(ss, fmt.Sprintf(`{"date":%q,"asleep_sec":%d,"deep_sec":3600}`, d, 7*3600))
		if i%7 != 6 {
			ws = append(ws, fmt.Sprintf(`{"type":"cycling","start":"%sT07:00:00-05:00","end":"%sT07:45:00-05:00","avg_hr":128,"source_name":"Peloton"}`, d, d))
		}
	}
	// Today (Mon 12-14): a ride already done, plus last night's sleep.
	ws = append(ws, `{"type":"cycling","start":"2026-12-14T06:30:00-05:00","end":"2026-12-14T07:15:00-05:00","source_name":"Peloton"}`)
	ss = append(ss, `{"date":"2026-12-14","asleep_sec":27000}`)
	// Bad records: unit mix-up and an invented type.
	ms = append(ms, `{"date":"2026-12-13","metric":"body_mass","value":180000}`)
	ws = append(ws, `{"type":"zumba","start":"2026-12-13T07:00:00-05:00","end":"2026-12-13T08:00:00-05:00"}`)
	return fmt.Sprintf(`{"schema_version":1,"source":"test","workouts":[%s],"metrics":[%s],"sleep":[%s]}`,
		strings.Join(ws, ","), strings.Join(ms, ","), strings.Join(ss, ","))
}

const planJSON = `{"name":"Base block","items":[
 {"day":"mon","type":"cycling","minutes":45,"intensity":"z2"},
 {"day":"tue","type":"strength","minutes":40,"intensity":"heavy"},
 {"day":"thu","type":"cycling","minutes":30,"intensity":"intervals"},
 {"type":"running","minutes":30,"intensity":"easy"}]}`

func TestEndToEnd(t *testing.T) {
	h := newHarness(t)

	var ing struct {
		Workouts struct{ Inserted, Updated int }
		Rejected []struct{ Kind, Reason string }
	}
	h.mustJSON(&ing, batch(), "ingest")
	if ing.Workouts.Inserted != 31 || len(ing.Rejected) != 2 {
		t.Fatalf("ingest: %+v", ing)
	}
	// Re-ingesting the same batch is idempotent.
	h.mustJSON(&ing, batch(), "ingest")
	if ing.Workouts.Inserted != 0 || ing.Workouts.Updated != 31 {
		t.Fatalf("re-ingest should only update: %+v", ing)
	}

	var plan struct {
		EffectiveFrom string `json:"effective_from"`
	}
	h.mustJSON(&plan, planJSON, "plan", "set")
	if plan.EffectiveFrom != "2026-12-14" {
		t.Errorf("plan should default to this Monday, got %s", plan.EffectiveFrom)
	}

	var week struct {
		Completed int `json:"completed_sessions"`
		Sessions  []struct{ Day, Type, Status string }
	}
	h.mustJSON(&week, "", "week")
	if week.Completed != 1 || week.Sessions[0].Status != "done" || week.Sessions[1].Status != "upcoming" {
		t.Errorf("week: %+v", week)
	}

	var today struct {
		Readiness struct {
			Status  string
			Signals []struct{ Name, Status, Reason string }
		}
		Done   []struct{ Type string } `json:"done_today"`
		Advice []string
	}
	h.mustJSON(&today, "", "today")
	if today.Readiness.Status != "green" || len(today.Done) != 1 {
		t.Errorf("today: %+v", today)
	}
	if !strings.Contains(strings.Join(today.Advice, " "), "running") {
		t.Errorf("open flexible run should be suggested: %v", today.Advice)
	}

	// Human output renders without panicking.
	for _, args := range [][]string{{"today"}, {"week"}, {"readiness"}, {"status"}, {"trend", "hrv_sdnn", "--weeks", "6"}, {"history", "--from", "2026-12-07"}, {"plan", "show"}} {
		if out, code := h.run("", args...); code != 0 || out == "" {
			t.Errorf("%v: code %d out %q", args, code, out)
		}
	}

	var lr struct {
		Sets []struct{ Reps int }
		Next struct {
			Rule     string
			WeightLb float64 `json:"weight_lb"`
		}
	}
	h.mustJSON(&lr, "", "lift", "log", "goblet squat 3x12@50", "--date", "yesterday")
	if len(lr.Sets) != 3 || lr.Next.Rule != "increase" || lr.Next.WeightLb != 55 {
		t.Errorf("lift log: %+v", lr)
	}
	// Correcting the log replaces rather than appends.
	h.mustJSON(&lr, "", "lift", "log", "goblet", "squat", "12,12,10@50", "--date", "yesterday")
	if lr.Next.Rule != "repeat" {
		t.Errorf("corrected log should repeat 50 lb: %+v", lr)
	}
	if c, _ := h.st.Counts(); c.StrengthSets != 3 {
		t.Errorf("want 3 sets after correction, got %d", c.StrengthSets)
	}

	// Export → restore into a fresh store reproduces everything.
	dir := t.TempDir()
	h.mustJSON(&struct{}{}, "", "export", "--dir", dir)
	before, _ := h.st.Counts()
	h2 := newHarness(t)
	h2.mustJSON(&struct{}{}, "", "restore", "--dir", dir)
	after, _ := h2.st.Counts()
	if before != after {
		t.Errorf("restore mismatch:\n before %+v\n after  %+v", before, after)
	}
	// Export is byte-stable, so git diffs stay clean.
	dir2 := t.TempDir()
	h2.mustJSON(&struct{}{}, "", "export", "--dir", dir2)
	for _, f := range []string{"/config.json", "/months/2026-12.json"} {
		a, b := readFile(t, dir+f), readFile(t, dir2+f)
		if a != b {
			t.Errorf("%s differs after round trip", f)
		}
	}

	if out, code := h.run("", "trend", "nonsense"); code == 0 || !strings.Contains(out, "unknown metric") {
		t.Errorf("bad metric should error helpfully: %s", out)
	}
	if out, code := h.run(`{"name":"x","items":[],"typo":1}`, "plan", "set"); code == 0 || !strings.Contains(out, "unknown field") {
		t.Errorf("unknown JSON fields should be rejected: %s", out)
	}
}

func TestMCPStdio(t *testing.T) {
	h := newHarness(t)
	h.run(batch(), "ingest")
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"week","arguments":{"date":"2026-12-10"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"lift_log","arguments":{"text":"nonsense"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"history","arguments":{"from":"2026-12-12"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"bogus"}`,
	}, "\n")
	out, code := h.run(in, "mcp")
	if code != 0 {
		t.Fatal(out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 6 { // the notification gets no reply
		t.Fatalf("want 6 responses, got %d:\n%s", len(lines), out)
	}
	var resp []map[string]any
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		resp = append(resp, m)
	}
	if v := resp[0]["result"].(map[string]any)["protocolVersion"]; v != "2025-06-18" {
		t.Errorf("protocol %v", v)
	}
	if n := len(resp[1]["result"].(map[string]any)["tools"].([]any)); n != 13 {
		t.Errorf("want 13 tools, got %d", n)
	}
	week := resp[2]["result"].(map[string]any)
	if week["isError"] == true || week["structuredContent"].(map[string]any)["total_minutes"].(float64) != 270 {
		t.Errorf("week call: %v", week)
	}
	if resp[3]["result"].(map[string]any)["isError"] != true {
		t.Error("bad lift text should be a tool error the model can read")
	}
	if _, ok := resp[4]["result"].(map[string]any)["structuredContent"].(map[string]any)["result"]; !ok {
		t.Error("array results should be wrapped in an object for structuredContent")
	}
	if resp[5]["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Error("unknown method should be -32601")
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := readFileBytes(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExamplesValidate(t *testing.T) {
	h := newHarness(t)
	var ing struct{ Rejected []any }
	h.mustJSON(&ing, readFile(t, "../../examples/batch.json"), "ingest")
	if len(ing.Rejected) != 0 {
		t.Errorf("examples/batch.json rejected: %v", ing.Rejected)
	}
	if out, code := h.run(readFile(t, "../../examples/plan.json"), "plan", "set"); code != 0 {
		t.Errorf("examples/plan.json: %s", out)
	}
	if out, code := h.run("", "schema"); code != 0 || !strings.Contains(out, "schema_version") {
		t.Error("schema command broken")
	}
}
