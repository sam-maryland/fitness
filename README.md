# fitness

A training log, weekly plan and coaching rules engine that any AI agent can
drive. Go, SQLite, one static binary. No agent, vendor or app is baked in.

```
                ┌──────────── inbound adapters ────────────┐
 any agent with │  workout ingest        (canonical JSON)  │
 a Health       │  workout import apple-health export.zip  │
 connector ───▶ └──────────────────┬───────────────────────┘
                                   ▼
                    model (contract) → validate → SQLite
                                   │
                     analysis: adherence · readiness · trends · progression
                                   │
                ┌──────────── outbound interfaces ─────────┐
                │  CLI with --json      MCP (stdio / HTTP) │
                └──────────────────────────────────────────┘
                                   │
                    export → git data repo  (restore rebuilds the DB)
```

**Design rules**

- The core knows nothing about any agent. Grok Bot, Claude, ChatGPT or a
  shell script are all just callers.
- Every number an agent quotes comes from a deterministic rule with a
  written reason. The model coaches; the code decides what the data says.
- Input is validated per record (types, units, plausible ranges). Bad
  records are rejected with a reason instead of being stored.
- All writes are idempotent, so overlapping pulls are safe and a missed
  day heals on the next run.
- The git data repo is the durable copy; SQLite is a rebuildable cache.

## Setup

```sh
go test ./...          # Go 1.26+; SQLite is modernc.org/sqlite (pure Go, no cgo)
go build -o workout ./cmd/workout
```

### One-time backfill from Apple Health

On the iPhone: Health → profile picture → **Export All Health Data**, then:

```sh
./workout import apple-health ~/Downloads/export.zip --since 2025-01-01
```

The importer streams the file (a 556 MB export takes under a second) and
keeps only workouts, sleep and the daily metrics below. Per-second heart-rate
samples are skipped.

### Set a plan

```sh
./workout plan set --file examples/plan.json
./workout today
./workout week
```

## Commands

| Command | What it does |
|---|---|
| `today [--date D]` | Day's planned sessions, readiness, advice (downgrades hard work when recovery is poor) |
| `week [--date D]` | Plan vs actual Mon–Sun, adherence % over sessions due so far |
| `readiness [--date D]` | Each recovery signal, its status and why |
| `trend METRIC [--weeks N]` | Weekly series + least-squares slope (`trend --list`) |
| `history --from D [--to D]` | Workouts, deduplicated across sources |
| `plan show` / `plan set --file F` | Weekly template; old plans are kept so past weeks are judged fairly |
| `lift log "squat 3x8@185"` | Log working sets; re-logging the same day replaces |
| `lift next EXERCISE` | Next weight and reps from double progression |
| `lift set EXERCISE --sets 3 --reps 6-10 --inc 5` | Per-exercise progression settings |
| `ingest [--file F]` | Canonical batch from stdin or a file |
| `export --dir D` / `restore --dir D` | Git-friendly snapshot / rebuild |
| `status` | Counts, freshness, stale-feed warning |
| `schema` | JSON Schema for `ingest` |
| `mcp [--http :8787]` | MCP server on stdio or streamable HTTP |

Everything takes `--json`. Config: `--db` / `$WORKOUT_DB`, `--tz` / `$WORKOUT_TZ`.

## The rules

**Readiness** (`internal/analysis/readiness.go`). Each signal is compared
with *your own* baseline:

| Signal | Yellow | Red |
|---|---|---|
| HRV, 7-day mean vs prior 30 days | ≤ −1 SD | ≤ −2 SD |
| HRV, last 1–2 days vs the same baseline (catches a sudden drop the week can hide) | ≤ −1 SD over 2 days, or ≤ −1.5 SD on a single day | ≤ −2 SD over 2 days, or ≤ −2.5 SD on a single day |
| Resting HR, 7-day mean vs prior 30 days | +3 bpm | +6 bpm |
| Resting HR, last 1–2 days vs the same baseline | +3 bpm over 2 days, or +4 bpm on a single day | +6 bpm over 2 days, or +7 bpm on a single day |
| Last night's sleep | < 6 h, or 1.5 h under your average | < 5 h |
| Respiratory rate, last night vs prior 30 days | +1.0 breaths/min or +2 SD | +2.0 breaths/min or +3 SD |
| Overnight wrist temp vs baseline | +0.5 °C | +1.0 °C |
| Training load, last 7 days vs prior 4-week average (golf, walking and mobility excluded) | ratio 1.5 | ratio 2.0 |

HRV and resting HR take the worse of the 7-day trend and the acute 1–2 day
check. Elevated respiratory rate can indicate illness or poor recovery.
Overall readiness is red if any signal is red or two are yellow, yellow if
one is yellow, green otherwise. Missing data makes a signal "unknown" and
never counts against you.

**Adherence.** Fixed-day items match a workout of the same type that day.
Flexible items take any remaining workout of their type that week. Then
fixed items still open accept a session moved to another day. A workout
under half the planned minutes doesn't count.

**Dedupe.** Same type, more than 50% overlap = one session (Peloton and the
Watch both logging one ride). The copy with heart rate wins, then the longer.

**Double progression.** Work in a rep range at a fixed weight. When every
working set reaches the top, add the increment and restart at the bottom.
Two sessions in a row with a set below the bottom → deload ~10%. Otherwise
repeat the weight and add reps. Warm-up sets (anything lighter than the top
weight) are ignored.

## Running it from an agent

**Shell agents** (Grok Bot's VM, Claude Code, OpenClaw): run
`WORKOUT_REPO=sam-maryland/fitness WORKOUT_DATA_REPO=sam-maryland/fitness-data scripts/agent-bootstrap.sh`
(installs the binary, clones the data repo, builds the DB under `/workspace`
when present, since only `/workspace` survives VM recovery), then load
`skill/SKILL.md`. Daily syncs go through `scripts/agent-sync.sh batch.json`.

**MCP clients:**

```json
{ "mcpServers": { "workout": { "command": "workout", "args": ["mcp"],
  "env": { "WORKOUT_DB": "/path/to/workout.db" } } } }
```

or over HTTP: `WORKOUT_MCP_TOKEN=... workout mcp --http :8787` and point the
client at `http://host:8787/mcp` with `Authorization: Bearer <token>`.

**Daily sync.** Schedule the agent that has an Apple Health connector to run
the "Daily sync" section of `skill/SKILL.md`: pull the last 48 hours, run
`workout ingest`, export, commit to the data repo.

## Data repo

```
fitness-data/            (private)
  config.json            plans + lift settings
  months/2026-12.json    workouts, metrics, sleep, strength for the month
```

Output is sorted and stable, so a sync that changes nothing produces no diff.
To rebuild anywhere: `workout restore --dir fitness-data`.
