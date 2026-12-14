#!/bin/sh
# Install the latest release into $DIR (default /workspace/bin on agent VMs, else ~/.local/bin).
# Agents: run this at the start of a session; it is a no-op when already current.
set -eu
REPO="${WORKOUT_REPO:?set WORKOUT_REPO=sam-maryland/fitness}"
DIR="${DIR:-$( [ -d /workspace ] && echo /workspace/bin || echo "$HOME/.local/bin" )}"
os=$(uname -s | tr '[:upper:]' '[:lower:]')
case $(uname -m) in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) echo "unsupported arch" >&2; exit 1 ;; esac
tag=$(gh release view --repo "$REPO" --json tagName -q .tagName)
if [ -x "$DIR/workout" ] && [ "$("$DIR/workout" version)" = "$tag" ]; then exit 0; fi
mkdir -p "$DIR"
tmp=$(mktemp -d)
gh release download "$tag" --repo "$REPO" -p "workout-$os-$arch" -p SHA256SUMS -D "$tmp"
(cd "$tmp" && grep " workout-$os-$arch\$" SHA256SUMS | sha256sum -c -)
install -m 0755 "$tmp/workout-$os-$arch" "$DIR/workout"
rm -rf "$tmp"
echo "installed workout $tag to $DIR"
