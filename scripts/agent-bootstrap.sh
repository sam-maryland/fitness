#!/bin/sh
# One-time (and safe to re-run) setup on an agent's machine.
#   WORKOUT_REPO       sam-maryland/fitness        (code repo with releases)
#   WORKOUT_DATA_REPO  sam-maryland/fitness-data   (private data repo)
# Installs the binary, clones the data repo, and builds the local DB from it.
set -eu
: "${WORKOUT_REPO:?set WORKOUT_REPO=sam-maryland/fitness}"
: "${WORKOUT_DATA_REPO:?set WORKOUT_DATA_REPO=sam-maryland/fitness-data}"
ROOT="${WORKOUT_HOME:-$( [ -d /workspace ] && echo /workspace || echo "$HOME/.workout" )}"
BIN="$ROOT/bin"; DATA="$ROOT/fitness-data"; DB="$ROOT/workout.db"
mkdir -p "$ROOT"

DIR="$BIN" WORKOUT_REPO="$WORKOUT_REPO" sh "$(dirname "$0")/install.sh"

if [ -d "$DATA/.git" ]; then
  git -C "$DATA" pull --ff-only --quiet
else
  gh repo clone "$WORKOUT_DATA_REPO" "$DATA" -- --quiet
fi

if [ ! -f "$DB" ]; then
  "$BIN/workout" --db "$DB" restore --dir "$DATA"
fi

cat > "$ROOT/env.sh" <<ENV
export PATH="$BIN:\$PATH"
export WORKOUT_DB="$DB"
export WORKOUT_DATA_DIR="$DATA"
export WORKOUT_TZ="\${WORKOUT_TZ:-America/New_York}"
ENV
echo "ready: source $ROOT/env.sh"
"$BIN/workout" --db "$DB" status
