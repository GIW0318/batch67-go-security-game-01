#!/usr/bin/env bash
# Convenience wrapper: the sandbox/relay HOME may point at a read-only default
# GOCACHE, so default to a writable cache under /tmp (override with GOCACHE).
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
export GOCACHE="${GOCACHE:-/tmp/uid74311-go-cache}"
export GOPATH="${GOPATH:-/tmp/uid74311-gopath}"
export GOTMPDIR="${GOTMPDIR:-/tmp}"
mkdir -p "$GOCACHE" "$GOPATH" "$GOTMPDIR"
exec go test ./... "$@"
