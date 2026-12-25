#!/bin/bash
# Loopback S3 protocol fixture. No cloud accounts or external traffic.
set -euo pipefail
test -f /.dockerenv
mkdir -p /tmp/s3/thebackup
export TEST_S3_SECRET="$(head -c 36 /dev/urandom | base64 | tr / _)"
RCLONE_AUTH_KEY="\"labuser,$TEST_S3_SECRET\"" /rclone serve s3 /tmp/s3 --addr 127.0.0.1:19000 >/tmp/server.log 2>&1 &
server=$!
trap 'if kill -0 "$server" 2>/dev/null; then kill "$server"; wait "$server" || test $? -eq 143; fi' EXIT
for n in $(seq 100); do
 if (echo >/dev/tcp/127.0.0.1/19000) 2>/dev/null; then break; fi
 if ! kill -0 "$server" 2>/dev/null; then break; fi
 sleep .1
done
if ! kill -0 "$server" 2>/dev/null; then sed "s/$TEST_S3_SECRET/[redacted]/g" /tmp/server.log; exit 1;fi
if wget -qO /dev/null http://127.0.0.1:19000/; then echo "Missing S3 authentication"; exit 1;fi
TEST_S3=1 TEST_RESTIC=/restic bash /tests/go.sh service TestResticRoundTrip
bash /tests/switch-remote.sh s3
