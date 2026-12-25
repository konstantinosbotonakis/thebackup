#!/bin/bash
# Run one Go test inside a container: go.sh PACKAGE TEST [FLAGS]
# A test that is missing or skipped counts as a failure.
set -euo pipefail
log=$(mktemp)
"/suites/$1.test" -test.v -test.run "^$2\$" "${@:3}" 2>&1 | tee "$log"
grep -q "^--- PASS: $2 " "$log"
