---
name: verify
description: Test the fitness `workout` CLI and MCP server end to end on this machine, against a throwaway database. Use when finishing a change, before reporting work as done, and in the weekly maintenance pass.
---

# Verify fitness locally

Run every block from the repository root in bash. Nothing here may touch Sam's
real data. A pass means: CI checks green, every expected result below matches,
and cleanup done.

## 0. Safety first (read before running anything)

This machine may hold a real store: a live database (+ `-wal`, `-shm`), a clone
of the private data repo, an installed `workout` binary, and an env file that
sets `WORKOUT_DB` and `WORKOUT_DATA_DIR`. Do not read, write, source or run any
of them. The CLI picks its DB from `--db`, else `$WORKOUT_DB`,
else `~/.local/share/workout/workout.db`, so every command below passes `--db`
inside a temp dir, with `HOME` pointed at a temp dir and the `WORKOUT_*` vars unset.

## 1. Prerequisites and install

- Go: `go.mod` says `go 1.26.0`; CI uses that via `go-version-file: go.mod`.
  Newer Go works (checked with 1.27.3). No cgo: SQLite is `modernc.org/sqlite v1.64.0`.
- `jq` and `curl` (used only by the checks below).
- Network to the Go module proxy on first run (or a warm module cache).

Create the sandbox once. It writes `/tmp/workout-verify/env.sh`; source it in
**every** new shell before any other command.

```bash
V=/tmp/workout-verify
rm -rf "$V" && mkdir -p "$V/home"
cat > "$V/env.sh" <<EOF
unset WORKOUT_DB WORKOUT_DATA_DIR WORKOUT_HOME WORKOUT_MCP_TOKEN WORKOUT_REPO WORKOUT_DATA_REPO
export GOMODCACHE="$(go env GOMODCACHE)" GOCACHE="$(go env GOCACHE)" GOPATH="$(go env GOPATH)" GOENV="$(go env GOENV)"
export HOME="$V/home" WORKOUT_TZ=America/New_York
V="$V"
w() { "$V/workout" --db "$V/workout.db" "\$@"; }
EOF
. "$V/env.sh"
env | grep '^WORKOUT_'; echo "HOME=$HOME"
go mod download
```

Expected: only `WORKOUT_TZ=America/New_York` and `HOME=/tmp/workout-verify/home`.
The Go cache vars are pinned before `HOME` changes so modules are not
re-downloaded into the temp home (read-only files there make `rm -rf` fail).

## 2. Automated checks (exactly what `.github/workflows/ci.yml` runs)

```bash
. /tmp/workout-verify/env.sh
go mod tidy -diff && echo tidy-ok
go vet ./... && echo vet-ok
go test -race -count=1 ./...
```

Expected: `tidy-ok` (no diff output), `vet-ok`, and `ok` for `internal/analysis`,
`internal/cli`, `internal/importer/applehealth`, `internal/store`,
`internal/store/sqlite`; the rest report `[no test files]`. No `FAIL`.
(`go test -race -count=1 -v ./... | grep -c '^--- PASS'` gave 22 on 2026-12-23.)
There is no separate lint or type-check step in the repo; `go vet` plus the
compiler is it.

Build the CLI into the sandbox (never over an installed copy; repo-root
`./workout` is git-ignored but the sandbox is cleaner):

```bash
. /tmp/workout-verify/env.sh
go build -o "$V/workout" ./cmd/workout && "$V/workout" version
```

Expected: `dev` (release builds set `-X main.version`).

## 3. Start it locally (MCP over HTTP)

The CLI is not a service, except `workout mcp`. Stdio is exercised in step 4f.
For HTTP, bind to localhost with a throwaway token:

```bash
. /tmp/workout-verify/env.sh
WORKOUT_MCP_TOKEN=verify-local-token "$V/workout" --db "$V/workout.db" mcp --http 127.0.0.1:18787 >"$V/http.log" 2>&1 &
echo $! > "$V/http.pid"; sleep 1; cat "$V/http.log"
```

Expected: `workout MCP listening on 127.0.0.1:18787/mcp`. Leave it running for step 4f.
Call the binary directly here, not `w`: backgrounding the function would make
`$!` the subshell's pid and the cleanup `kill` would miss the server. Keep
both redirects, or a tool that waits for stdout to close will hang.

## 4. Exercise it like a user

Dates are fixed to the example data (batch covers 2026-12-13/14; 2026-12-14 is
a Monday). `plan set` without `effective_from` starts the plan on the current
real week's Monday, so past dates would show no plan; the copy below pins it.

### a. Plan and ingest

```bash
. /tmp/workout-verify/env.sh
jq '. + {effective_from: "2026-12-07"}' examples/plan.json > "$V/plan.json"
w plan set --file "$V/plan.json"
w ingest --file examples/batch.json
w ingest --file examples/batch.json
w plan show --date 2026-12-14 --json | jq -c '{name, effective_from, n: (.items|length)}'
```

Expected:
- `plan set` prints `Base + strength intro (from 2026-12-07)` and 7 item lines.
- First ingest: `workouts +1 ~0  metrics +4 ~0  sleep +1 ~0  strength +0 ~0`.
- Second ingest (idempotent): `workouts +0 ~1  metrics +0 ~4  sleep +0 ~1  strength +0 ~0`.
- `{"name":"Base + strength intro","effective_from":"2026-12-07","n":7}`.

### b. Daily views

```bash
. /tmp/workout-verify/env.sh
w today --date 2026-12-14
w readiness --date 2026-12-14 --json | jq -c '{status, s: [.signals[] | "\(.name)=\(.status)"]}'
w week --date 2026-12-14 | tail -1
w week --date 2026-12-13 | tail -2
w history --from 2026-12-01 --to 2026-12-31
```

Expected:
- `today`: `2026-12-14  readiness: ● GREEN`, `slept 7.0 h last night`, advice `Do the 45 min z2 cycling as planned.`
- readiness: `{"status":"green","s":["hrv=unknown","resting_hr=unknown","sleep=green","respiratory_rate=unknown","wrist_temp=unknown","training_load=unknown"]}` (unknown = not enough history, by design).
- week of 12-14: `adherence 0% (0 of 7 due)  total 0 min`.
- week of 12-07: `✓ any day     60 min z2 cycling   [2026-12-13 45 min  avg 132 bpm]` then `adherence 14% (1 of 7 due)  total 45 min`.
- history: one line, `2026-12-13  cycling      45 min  avg 132 bpm  Peloton`.

### c. Strength

```bash
. /tmp/workout-verify/env.sh
w lift set squat --sets 3 --reps 6-10 --inc 5 --json | jq -c .
w lift log "squat 3x10@185" --date 2026-12-15
w lift next squat --json | jq -c '{weight_lb, target_reps, rule}'
w lift log "bench press 8,8,7@135" --date 2026-12-15
w lift log "bench press 8,8,8@135" --date 2026-12-15
```

Expected:
- `{"exercise":"squat","sets":3,"rep_low":6,"rep_high":10,"increment_lb":5}`
- `logged 3 sets of squat`, `squat next: 3 x 6-10 @ 190 lb  [increase]`
- `{"weight_lb":190,"target_reps":"6-10","rule":"increase"}`
- Both bench logs: `bench press next: 3 x 8-12 @ 135 lb  [repeat]` (default config; the re-log replaces the day's sets).

### d. Status and trend

```bash
. /tmp/workout-verify/env.sh
w status --json | jq -c '{workouts, metric_rows, sleep_nights, strength_sets, plans, first_date, last_date, latest_metric_date, stale: (.stale_warning != null)}'
w trend --list | wc -l
w trend resting_hr --weeks 4 | head -1
```

Expected:
`{"workouts":1,"metric_rows":4,"sleep_nights":1,"strength_sets":6,"plans":1,"first_date":"2026-12-13","last_date":"2026-12-13","latest_metric_date":"2026-12-14","stale":true}`,
then `25`, then `resting_hr (bpm): insufficient`. `stale_warning` and `latest_*`
use the real clock (2-day and 60-day windows): `stale` is always true now, and
`latest_metric_date` drops out after 2027-02-12. Trend series are anchored to
the real current week, so don't assert their rows.

### e. Export / restore round trip (temp dirs only)

```bash
. /tmp/workout-verify/env.sh
w export --dir "$V/snap"
find "$V/snap" -type f | sort
"$V/workout" --db "$V/restored.db" restore --dir "$V/snap"
diff <(w status --json) <("$V/workout" --db "$V/restored.db" status --json) && echo status-same
"$V/workout" --db "$V/restored.db" export --dir "$V/snap2" >/dev/null
diff -r "$V/snap" "$V/snap2" && echo export-identical
```

Expected: `wrote 2 files to /tmp/workout-verify/snap`; `config.json` and
`months/2026-12.json`; restore `workouts +1 ~0  metrics +4 ~0  sleep +1 ~0  strength +6 ~0`;
`status-same`; `export-identical`.

### f. MCP over stdio, then HTTP

```bash
. /tmp/workout-verify/env.sh
printf '%s\n' \
 '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"verify","version":"0"}}}' \
 '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
 '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
 '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"status","arguments":{}}}' \
 '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"today","arguments":{"date":"2026-12-14"}}}' \
 | w mcp | jq -c '{id, v: .result.protocolVersion, tools: (.result.tools // [] | map(.name)), sc: (.result.structuredContent // {} | {workouts, strength_sets, status: .readiness.status}), isError: .result.isError}'

curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18787/mcp -d '{"jsonrpc":"2.0","id":1,"method":"ping"}'
curl -s -H 'Authorization: Bearer verify-local-token' -X POST http://127.0.0.1:18787/mcp \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"status","arguments":{}}}' | jq -c '.result.structuredContent | {workouts, metric_rows, strength_sets}'
curl -s -o /dev/null -w '%{http_code}\n' -H 'Authorization: Bearer verify-local-token' http://127.0.0.1:18787/mcp
```

Expected stdio: 4 lines (the notification gets no reply). id 1 `"v":"2025-06-18"`;
id 2 lists 13 tools `today, week, readiness, trend, history, plan_get, plan_set, lift_log, lift_next, lift_configure, ingest, schema, status`;
id 3 `"workouts":1,"strength_sets":6`; id 4 `"status":"green"`; `isError` is `null` everywhere.
Expected HTTP: `401` without the token, `{"workouts":1,"metric_rows":4,"strength_sets":6}` with it, `405` for GET.

## 5. Edge cases

Run after step 4 (the first one adds a metric row).

```bash
. /tmp/workout-verify/env.sh
echo '{"schema_version":1,"source":"manual","metrics":[{"date":"2026-12-15","metric":"resting_hr","value":500},{"date":"2026-12-15","metric":"resting_hr","value":55}]}' | w ingest --json > "$V/rej.json"; echo exit=$?; jq -c '{metrics, rejected}' "$V/rej.json"
echo '{"schema_version":1,"source":"manual","metrics":[{"date":"2030-01-01","metric":"steps","value":5}]}' | w ingest --json | jq -r '.rejected[0].reason'
echo '{"schema_version":1,"source":"manual","metricz":[]}' | w ingest; echo exit=$?
w --tz Mars/Base today --date 2026-12-14; echo exit=$?
w today --date 2026-13-40; echo exit=$?
w history; echo exit=$?
w lift log "squat banana" --date 2026-12-15; echo exit=$?
w lift set squat --reps 10; echo exit=$?
w trend resting_hr --weeks 520; echo exit=$?
w mcp --http 127.0.0.1:18788; echo exit=$?
echo '{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"nope","arguments":{}}}' | w mcp
ls "$HOME/.local/share/workout" 2>&1 || true   # missing dir is the expected result
```

Expected, in order:
- `exit=0` and `{"metrics":{"inserted":1,"updated":0},"rejected":[{"kind":"metric","index":0,"reason":"resting_hr value 500 outside plausible range 30-120 bpm"}]}`: the bad record is rejected, the good one kept, exit stays 0 (`scripts/agent-sync.sh` greps for `"reason"` instead).
- `date is in the future`
- `error: parse JSON: json: unknown field "metricz"`, `exit=1`
- `error: --tz "Mars/Base": unknown time zone Mars/Base`, `exit=2`
- `error: date "2026-13-40": want YYYY-MM-DD, today or yesterday`, `exit=1`
- `error: history needs --from`, `exit=2`
- `error: could not parse "squat banana": ...`, `exit=1`
- `error: --reps must look like 8-12`, `exit=2`
- `error: weeks must be 2-104`, `exit=1`
- `error: set WORKOUT_MCP_TOKEN ... or pass --insecure`, `exit=2` (no server starts)
- `{"jsonrpc":"2.0","id":9,"error":{"code":-32602,"message":"unknown tool \"nope\""}}`
- `ls: cannot access '/tmp/workout-verify/home/.local/share/workout': No such file or directory` (default DB path never used).

## 6. Cleanup

```bash
. /tmp/workout-verify/env.sh
kill "$(cat "$V/http.pid")"
rm -rf /tmp/workout-verify
git status --short
```

Expected: `rm` succeeds silently; `git status --short` shows only your own
change (delete a repo-root `./workout` or `dist/` if you built one there).

## 7. Not testable locally

- The `release` job in `ci.yml` (cross-compiles linux/amd64, linux/arm64, darwin/arm64, then `gh release create`): runs only on a pushed `v*` tag and publishes. Locally you can at most cross-compile into the sandbox, e.g. `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$V/workout-darwin-arm64" ./cmd/workout`.
- `scripts/install.sh`, `scripts/agent-bootstrap.sh`, `scripts/agent-sync.sh`: they download releases with `gh`, clone/pull/push the private data repo, and write outside the sandbox by default.
- Apple Health import of a real `export.zip`: no fixture in the repo and real exports are private; `internal/importer/applehealth` tests cover it with synthetic XML.
- HRV, resting HR, respiratory rate, wrist temp and load signals: need 2–4 weeks of history; the example batch has one day, so they read `unknown` (rules covered by `internal/analysis` tests).
- Clock-dependent output (`status` freshness, `trend` windows, default `--date`, default plan `effective_from`): there is no flag to fake "now".
- Real MCP clients and HTTP behind a real host/TLS.

## 8. Never run during verification

These touch production data, the installed binary, or publish:

- `scripts/agent-bootstrap.sh`, `scripts/agent-sync.sh`, `scripts/install.sh`, with any arguments or environment variables.
- Sourcing the real store's env file, or running an installed `workout` binary.
- Any `workout` command without `--db /tmp/workout-verify/...` (it would fall back to `$WORKOUT_DB`), or with `--db` pointed at the live database.
- `workout export --dir "$WORKOUT_DATA_DIR"`, or any export/restore against a clone of the private data repo.
- `git -C "$WORKOUT_DATA_DIR" pull --ff-only --quiet`, `gh repo clone "$WORKOUT_DATA_REPO" "$DATA"`, and `git add -A` / `git commit` / `git push` inside the data repo.
- `git push` of this repo, and above all pushing a `v*` tag (triggers the `release` job); `gh release create "$GITHUB_REF_NAME" dist/*`.
- `workout import apple-health ~/Downloads/export.zip --since 2025-01-01` (Sam's real export) and `workout mcp --http` with `--insecure` on a non-localhost address.
