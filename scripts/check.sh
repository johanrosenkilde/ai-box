#!/bin/sh
# Formatting, vet and tests. Must pass before every commit.
#
# The tests run with HOME set to a sandbox folder that holds sentinel files at
# the places where ai-box keeps data, config and the host's Claude files. The
# script fails when a test changed or created anything in the sandbox, which
# is what a test that reached for default folders would do.
set -e
cd "$(dirname "$0")/.."
out=$(gofmt -l . 2>&1 | grep -v '^claude-box-sessions/' || true)
if [ -n "$out" ]; then
	echo "gofmt needed:" >&2
	echo "$out" >&2
	exit 1
fi
go vet ./...

# Go's own caches live under the real home folder, so fix them before it changes.
GOCACHE=$(go env GOCACHE)
GOMODCACHE=$(go env GOMODCACHE)
GOPATH=$(go env GOPATH)
GOFLAGS=$(go env GOFLAGS)
export GOCACHE GOMODCACHE GOPATH GOFLAGS

tmp=${TMPDIR:-/tmp}
sandbox=$(mktemp -d "${tmp%/}/ai-box-check.XXXXXX")
trap 'rm -rf "$sandbox"' EXIT
home="$sandbox/home"
for f in .claude/CLAUDE.md .claude.json .config/ai-box/config.toml \
	.local/share/ai-box/boxes/sentinel .cache/ai-box/sentinel; do
	mkdir -p "$home/$(dirname "$f")"
	echo "sentinel $f" >"$home/$f"
done
# The go tool itself writes telemetry counters under ~/Library.
snapshot() { (cd "$home" && find . -path ./Library -prune -o -print | LC_ALL=C sort | while read -r p; do
	if [ -f "$p" ]; then cksum <"$p"; fi
	echo "$p"
done); }
before=$(snapshot)

HOME="$home" go test ./...

if [ "$before" != "$(snapshot)" ]; then
	echo "a test changed the sandbox home folder, so it used a default folder:" >&2
	echo "$before" >"$sandbox/before"
	snapshot | diff "$sandbox/before" - >&2 || true
	exit 1
fi
