#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
: "${TEST_LINUX_RESTIC:?Set TEST_LINUX_RESTIC to the unpacked official restic 0.20.0 linux_amd64 binary}"
[[ "$TEST_LINUX_RESTIC" = /* && -x "$TEST_LINUX_RESTIC" ]]
temp=$(mktemp -d)
trap 'rm -rf -- "$temp"' EXIT
bash packaging/build.sh
bundle="$PWD/dist/thebackup-0.1.0-linux-amd64.tar.gz"
tar -xzf "$bundle" -C "$temp"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o "$temp/suite" .
docker build --platform linux/amd64 -t thebackup-test:local - < tests/Dockerfile
for suite in install panels sftp; do
 docker run --rm --platform linux/amd64 --network none \
   -v "$TEST_LINUX_RESTIC:/restic:ro" -v "$temp/suite:/suite:ro" \
   -v "$temp/thebackup-0.1.0/thebackup:/thebackup:ro" -v "$bundle:/bundle:ro" \
   -v "$PWD/packaging:/packaging:ro" -v "$PWD/tests:/tests:ro" \
   thebackup-test:local bash "/tests/$suite.sh"
done
