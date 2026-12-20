#!/usr/bin/env bash
# One-command, idempotent development environment setup.
set -euo pipefail

cd "$(dirname "$0")/.."

log() { printf '==> %s\n' "$*"; }
die() { printf 'bootstrap: %s\n' "$*" >&2; exit 1; }

command -v git >/dev/null || die "git is required"
command -v go >/dev/null || die "go is required (see go.mod for the version)"

log "checking toolchain"
go version

log "installing dependencies"
go mod download
(cd cmd/muster && go mod download)

log "verifying"
go vet ./...
go test ./...
(cd cmd/muster && go vet ./... && go test ./...)

log "bootstrap complete"
