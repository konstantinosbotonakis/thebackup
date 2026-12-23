#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=go1.27.5 GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=0 GOWORK=off
mkdir -p dist
go build -modfile=packaging/restic.mod -mod=readonly -trimpath -buildvcs=false \
  -o dist/restic-linux-amd64 github.com/restic/restic/cmd/restic
shasum -a 256 dist/restic-linux-amd64
