// Package cli is the command-line transport. Every command has --json for
// agents; without it, the main commands print a short human summary.
package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sam-maryland/fitness/internal/analysis"
	"github.com/sam-maryland/fitness/internal/app"
	"github.com/sam-maryland/fitness/internal/mcp"
	"github.com/sam-maryland/fitness/internal/model"
	"github.com/sam-maryland/fitness/internal/store"
)

// Opener opens the store at a path. main passes the SQLite opener; tests pass memory.
type Opener func(path string) (store.Store, error)

// Env is the process environment, injectable for tests.
type Env struct {
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Getenv  func(string) string
	Open    Opener
	Version string
	Now     func() time.Time
}

const usage = `workout: training log, plan and coaching rules for you and your agents.

Usage: workout [--db PATH] [--tz ZONE] [--json] <command> [args]

Daily
  today     [--date D]                 plan for the day, readiness, advice
  week      [--date D]                 plan vs actual for the week
  readiness [--date D]                 recovery signals and the reasons
  trend     METRIC [--weeks N]         weekly series + slope (workout trend --list)
  history   --from D [--to D]          workouts, deduplicated across sources

Plan and strength
  plan show [--date D]
  plan set  --file plan.json|-         weekly template (see README)
  lift log  "squat 3x8@185" [--date D]
  lift next EXERCISE
  lift set  EXERCISE --sets 3 --reps 8-12 --inc 5

Data
  ingest    [--file batch.json]        canonical batch from stdin or a file
  import apple-health export.zip [--since D]   backfill from the Health app export
  export    --dir DIR                  write the git-friendly snapshot
  restore   --dir DIR                  rebuild the database from a snapshot
  status                               counts and data freshness
  schema                               JSON Schema for ingest

Agents
  mcp [--http ADDR]                    MCP server on stdio, or streamable HTTP at ADDR/mcp
                                       (HTTP requires WORKOUT_MCP_TOKEN unless --insecure)

D is YYYY-MM-DD, today or yesterday. Database: --db, else $WORKOUT_DB, else
~/.local/share/workout/workout.db.
`

// Main runs one command and returns the exit code.
func Main(args []string, env Env) int {
	if err := run(args, env); err != nil {
		fmt.Fprintln(env.Stderr, "error:", err)
		var ue usageError
		if errors.As(err, &ue) {
			return 2
		}
		return 1
	}
	return 0
}

type usageError struct{ msg string }

func (u usageError) Error() string { return u.msg }

func run(args []string, env Env) error {
	g := flag.NewFlagSet("workout", flag.ContinueOnError)
	g.SetOutput(env.Stderr)
	g.Usage = func() { fmt.Fprint(env.Stderr, usage) }
	dbPath := g.String("db", "", "database path")
	tz := g.String("tz", "", "IANA time zone for calendar dates (default $WORKOUT_TZ or local)")
	asJSON := g.Bool("json", false, "machine-readable output")
	if err := g.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return usageError{err.Error()}
	}
	rest := g.Args()
	if len(rest) == 0 {
		fmt.Fprint(env.Stdout, usage)
		return nil
	}
	cmd, rest := rest[0], rest[1:]
	switch cmd {
	case "help", "-h", "--help":
		fmt.Fprint(env.Stdout, usage)
		return nil
	case "version":
		fmt.Fprintln(env.Stdout, env.Version)
		return nil
	case "schema":
		_, err := env.Stdout.Write(model.BatchSchema)
		return err
	}

	path := *dbPath
	if path == "" {
		path = env.Getenv("WORKOUT_DB")
	}
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		path = filepath.Join(home, ".local", "share", "workout", "workout.db")
	}
	st, err := env.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer st.Close()
	a := app.New(st)
	if env.Now != nil {
		a.Now = env.Now
	}
	zone := *tz
	if zone == "" {
		zone = env.Getenv("WORKOUT_TZ")
	}
	if zone != "" {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			return usageError{fmt.Sprintf("--tz %q: %v", zone, err)}
		}
		a.Loc = loc
	}

	c := &cmdCtx{a: a, env: env, json: *asJSON}
	// subcommands may also take --json after the command name
	rest, c.json = stripJSON(rest, c.json)
	switch cmd {
	case "today":
		return c.dated(rest, func(d string) (any, error) { return a.Today(d) }, printToday)
	case "week":
		return c.dated(rest, func(d string) (any, error) { return a.Week(d) }, printWeek)
	case "readiness":
		return c.dated(rest, func(d string) (any, error) { return a.Readiness(d) }, printReadiness)
	case "trend":
		return c.trend(rest)
	case "history":
		return c.history(rest)
	case "plan":
		return c.plan(rest)
	case "lift":
		return c.lift(rest)
	case "ingest":
		return c.ingest(rest)
	case "import":
		return c.importCmd(rest)
	case "export":
		return c.export(rest)
	case "restore":
		return c.restore(rest)
	case "status":
		s, err := a.Status()
		if err != nil {
			return err
		}
		return c.out(s, printStatus)
	case "mcp":
		return c.mcp(rest)
	}
	return usageError{fmt.Sprintf("unknown command %q (run `workout help`)", cmd)}
}

type cmdCtx struct {
	a    *app.App
	env  Env
	json bool
}

func stripJSON(args []string, cur bool) ([]string, bool) {
	out := args[:0:0]
	for _, a := range args {
		if a == "--json" || a == "-json" {
			cur = true
			continue
		}
		out = append(out, a)
	}
	return out, cur
}

func (c *cmdCtx) out(v any, text func(io.Writer, any)) error {
	if c.json || text == nil {
		enc := json.NewEncoder(c.env.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	text(c.env.Stdout, v)
	return nil
}

func (c *cmdCtx) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(c.env.Stderr)
	return fs
}

func (c *cmdCtx) dated(args []string, f func(string) (any, error), text func(io.Writer, any)) error {
	fs := c.flags("date")
	date := fs.String("date", "", "date")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	v, err := f(*date)
	if err != nil {
		return err
	}
	return c.out(v, text)
}

func (c *cmdCtx) trend(args []string) error {
	fs := c.flags("trend")
	weeks := fs.Int("weeks", 12, "weeks")
	list := fs.Bool("list", false, "list metrics")
	pos, err := parseMixed(fs, args)
	if err != nil {
		return usageError{err.Error()}
	}
	metric := strings.Join(pos, " ")
	if *list || metric == "" {
		return c.out(app.TrendMetrics(), func(w io.Writer, v any) {
			fmt.Fprintln(w, strings.Join(v.([]string), "\n"))
		})
	}
	r, err := c.a.Trend(metric, *weeks)
	if err != nil {
		return err
	}
	return c.out(r, printTrend)
}

func (c *cmdCtx) history(args []string) error {
	fs := c.flags("history")
	from := fs.String("from", "", "start date")
	to := fs.String("to", "", "end date")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if *from == "" {
		return usageError{"history needs --from"}
	}
	h, err := c.a.History(*from, *to)
	if err != nil {
		return err
	}
	return c.out(h, func(w io.Writer, v any) {
		for _, s := range v.([]analysis.WorkoutSummary) {
			fmt.Fprintf(w, "%s  %-9s %5.0f min%s  %s\n", s.Date, s.Type, s.Minutes, hr(s.AvgHR), s.Source)
		}
	})
}

func (c *cmdCtx) plan(args []string) error {
	if len(args) == 0 {
		return usageError{"plan show | plan set --file FILE"}
	}
	switch args[0] {
	case "show":
		fs := c.flags("plan show")
		date := fs.String("date", "", "date")
		if err := fs.Parse(args[1:]); err != nil {
			return usageError{err.Error()}
		}
		p, err := c.a.CurrentPlan(*date)
		if err != nil {
			return err
		}
		return c.out(p, printPlan)
	case "set":
		fs := c.flags("plan set")
		file := fs.String("file", "-", "plan JSON file, - for stdin")
		if err := fs.Parse(args[1:]); err != nil {
			return usageError{err.Error()}
		}
		var p model.Plan
		if err := c.readJSON(*file, &p); err != nil {
			return err
		}
		saved, err := c.a.SetPlan(p)
		if err != nil {
			return err
		}
		return c.out(saved, printPlan)
	}
	return usageError{"plan show | plan set --file FILE"}
}

func (c *cmdCtx) lift(args []string) error {
	if len(args) == 0 {
		return usageError{`lift log "squat 3x8@185" | lift next EXERCISE | lift set EXERCISE --sets N --reps LO-HI --inc LB`}
	}
	switch args[0] {
	case "log":
		fs := c.flags("lift log")
		date := fs.String("date", "", "date")
		pos, err := parseMixed(fs, args[1:]) // quoted or not: lift log bench press 8,8,7@135
		if err != nil {
			return usageError{err.Error()}
		}
		r, err := c.a.LogLift(*date, strings.Join(pos, " "))
		if err != nil {
			return err
		}
		return c.out(r, func(w io.Writer, v any) {
			lr := v.(app.LogResult)
			fmt.Fprintf(w, "logged %d sets of %s\n", len(lr.Sets), lr.Sets[0].Exercise)
			printNext(w, lr.Next)
		})
	case "next":
		ex := strings.Join(args[1:], " ")
		if ex == "" {
			return usageError{"lift next EXERCISE"}
		}
		n, err := c.a.NextLift(ex)
		if err != nil {
			return err
		}
		return c.out(n, func(w io.Writer, v any) { printNext(w, v.(analysis.NextLift)) })
	case "set":
		fs := c.flags("lift set")
		sets := fs.Int("sets", 3, "working sets")
		reps := fs.String("reps", "8-12", "rep range LO-HI")
		inc := fs.Float64("inc", 5, "increment in lb")
		pos, err := parseMixed(fs, args[1:]) // lift set bench press --reps 6-10
		if err != nil {
			return usageError{err.Error()}
		}
		ex := strings.Join(pos, " ")
		lo, hi, ok := strings.Cut(*reps, "-")
		l := model.Lift{Exercise: ex, Sets: *sets, IncrementLb: *inc}
		var e1, e2 error
		l.RepLow, e1 = strconv.Atoi(lo)
		l.RepHigh, e2 = strconv.Atoi(hi)
		if !ok || e1 != nil || e2 != nil {
			return usageError{"--reps must look like 8-12"}
		}
		saved, err := c.a.ConfigureLift(l)
		if err != nil {
			return err
		}
		return c.out(saved, nil)
	}
	return usageError{"lift log | lift next | lift set"}
}

func (c *cmdCtx) ingest(args []string) error {
	fs := c.flags("ingest")
	file := fs.String("file", "-", "batch JSON, - for stdin")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	var b model.Batch
	if err := c.readJSON(*file, &b); err != nil {
		return err
	}
	r, err := c.a.Ingest(b)
	if err != nil {
		return err
	}
	return c.out(r, printIngest)
}

func (c *cmdCtx) importCmd(args []string) error {
	if len(args) < 2 || args[0] != "apple-health" {
		return usageError{"import apple-health PATH [--since D]"}
	}
	fs := c.flags("import")
	since := fs.String("since", "", "only data on/after this date")
	pos, err := parseMixed(fs, args[1:])
	if err != nil || len(pos) != 1 {
		return usageError{"import apple-health PATH [--since D]"}
	}
	r, err := c.a.ImportAppleHealth(pos[0], *since)
	if err != nil {
		return err
	}
	return c.out(r, printIngest)
}

func (c *cmdCtx) export(args []string) error {
	fs := c.flags("export")
	dir := fs.String("dir", "", "output directory")
	if err := fs.Parse(args); err != nil || *dir == "" {
		return usageError{"export --dir DIR"}
	}
	files, err := c.a.Export(*dir)
	if err != nil {
		return err
	}
	return c.out(map[string]any{"files": files}, func(w io.Writer, v any) {
		fmt.Fprintf(w, "wrote %d files to %s\n", len(files), *dir)
	})
}

func (c *cmdCtx) restore(args []string) error {
	fs := c.flags("restore")
	dir := fs.String("dir", "", "snapshot directory")
	if err := fs.Parse(args); err != nil || *dir == "" {
		return usageError{"restore --dir DIR"}
	}
	r, err := c.a.Restore(*dir)
	if err != nil {
		return err
	}
	return c.out(r, printIngest)
}

func (c *cmdCtx) mcp(args []string) error {
	fs := c.flags("mcp")
	addr := fs.String("http", "", "listen address for streamable HTTP, e.g. :8787")
	insecure := fs.Bool("insecure", false, "allow HTTP without a token (localhost only!)")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	srv := mcp.NewServer(c.a, c.env.Version)
	if *addr == "" {
		return srv.ServeStdio(c.env.Stdin, c.env.Stdout)
	}
	token := c.env.Getenv("WORKOUT_MCP_TOKEN")
	if token == "" && !*insecure {
		return usageError{"set WORKOUT_MCP_TOKEN (clients send it as a Bearer token) or pass --insecure"}
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", srv.HTTPHandler(token))
	fmt.Fprintf(c.env.Stderr, "workout MCP listening on %s/mcp\n", *addr)
	return http.ListenAndServe(*addr, mux)
}

func (c *cmdCtx) readJSON(file string, v any) error {
	var r io.Reader = c.env.Stdin
	if file != "-" && file != "" {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields() // a typo'd field should fail loudly, not vanish
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("parse JSON: %w", err)
	}
	return nil
}

// parseMixed parses flags that may appear before, between or after
// positional arguments ("lift log bench press 8,8,7@135 --date yesterday"),
// which the standard flag package does not allow. It returns the positionals.
func parseMixed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			break
		}
		if args[0] == "--" {
			pos = append(pos, args[1:]...)
			break
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
	return pos, nil
}
