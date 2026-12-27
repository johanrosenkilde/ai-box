#!/bin/sh
# Formatting, vet and tests. Must pass before every commit.
set -e
cd "$(dirname "$0")/.."
out=$(gofmt -l . 2>&1 | grep -v '^claude-box-sessions/' || true)
if [ -n "$out" ]; then
	echo "gofmt needed:" >&2
	echo "$out" >&2
	exit 1
fi
go vet ./...
go test ./...
