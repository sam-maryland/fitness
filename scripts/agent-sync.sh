#!/bin/sh
# Daily sync after the agent has written a canonical batch to a file.
#   agent-sync.sh /path/to/batch.json
# Ingests (validated, idempotent), exports, commits and pushes the data repo,
# then prints status. Exits non-zero if any record was rejected, so the agent
# sees it and fixes the batch instead of silently losing data.
set -eu
BATCH="${1:?usage: agent-sync.sh batch.json}"
ROOT="${WORKOUT_HOME:-$( [ -d /workspace ] && echo /workspace || echo "$HOME/.workout" )}"
. "$ROOT/env.sh"

git -C "$WORKOUT_DATA_DIR" pull --ff-only --quiet
result=$(workout ingest --file "$BATCH" --json)
echo "$result"
rejected=$(printf '%s' "$result" | grep -c '"reason"' || true)

workout export --dir "$WORKOUT_DATA_DIR" --json >/dev/null
cd "$WORKOUT_DATA_DIR"
git add -A
if ! git diff --cached --quiet; then
  git commit --quiet -m "sync $(date +%Y-%m-%dT%H:%M)"
  git push --quiet
  echo "pushed data repo"
else
  echo "no changes"
fi
workout status --json

if [ "$rejected" -gt 0 ]; then
  echo "WARNING: $rejected record(s) rejected; fix them and re-run" >&2
  exit 3
fi
