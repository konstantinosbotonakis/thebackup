#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
: "${TEST_LINUX_RESTIC:?}" "${TEST_THEBACKUP:?}"
case ${1:-} in
 "") suite=recovery-host;;
 history) suite=history-host;;
 *) exit 2;;
esac
storage=$(docker volume create)
trap 'docker volume rm "$storage" >/dev/null' EXIT
keys=$(docker volume create)
trap 'docker volume rm "$storage" "$keys" >/dev/null' EXIT
for host in source destination;do
 docker run --rm --platform linux/amd64 --network none \
   -v "$TEST_LINUX_RESTIC:/restic:ro" -v "$TEST_THEBACKUP:/thebackup:ro" \
   -v "$storage:/storage" -v "$keys:/separate" -v "$PWD/tests:/tests:ro" \
   thebackup-test:local bash "/tests/$suite.sh" "$host"
done
