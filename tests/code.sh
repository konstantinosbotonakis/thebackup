#!/bin/bash
# Formatting, static checks, known vulnerabilities and the Go tests. Tests that
# need the backup engine run when TEST_RESTIC points to restic 0.20.0.
set -euo pipefail
cd "$(dirname "$0")/.."
wrong=$(gofmt -l ./*.go)
[[ -z $wrong ]] || { printf 'Run gofmt -w on:\n%s\n' "$wrong" >&2;exit 1; }
go vet .
GOOS=linux go vet .
for page in panel/*.js;do node --check "$page";done
for script in packaging/*.sh tests/*.sh;do bash -n "$script";done
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 .
go test -race -count=1 .
