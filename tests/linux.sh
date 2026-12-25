#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
bash packaging/restic.sh
TEST_LINUX_RESTIC="$PWD/dist/restic-linux-amd64"
[[ "$TEST_LINUX_RESTIC" = /* && -x "$TEST_LINUX_RESTIC" ]]
temp=$(mktemp -d)
trap 'rm -rf -- "$temp"' EXIT
bash packaging/build.sh
bundle="$PWD/dist/thebackup-0.1.0-linux-amd64.tar.gz"
tar -xzf "$bundle" -C "$temp"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o "$temp/suite" .
docker build --platform linux/amd64 -t thebackup-test:local - < tests/Dockerfile
docker run --rm --platform linux/amd64 --network none -v "$temp/suite:/suite:ro" \
  thebackup-test:local /suite -test.v -test.run '^TestVaultFileIntegrity$|^TestStoragePolicyFile$|^TestHookVaultImport$|^TestOrphanClaim$'
for suite in install panels pilot choose deleted location mfa conditions hooks job-hooks linked-jobs monitor activity reseller history-scale history-batch orphan-retention orphan-absent orphan-sftp account-recovery account-incremental account-powerloss account-scale files plans archives groups filter-library storage storage-capacity object-lock queue dns cron ssl ftp forwarders mail-rules sftp mail-filter mail-restrictions mail-pages mail-alerts fairness; do
 extra=()
 mode=()
 case "$suite" in
  orphan-sftp) suite=history-host;mode=(orphan-sftp);;
  orphan-absent) suite=history-host;mode=(absent);;
  orphan-retention) suite=history-host;mode=(orphan);;
  history-batch) suite=hooks;mode=(history-batch);;
  activity) suite=monitor;mode=(activity);;
  job-hooks) suite=hooks;mode=(whole);;
  linked-jobs) suite=hooks;mode=(linked);;
  filter-library) suite=groups;mode=(filters);;
  storage-capacity) suite=storage;mode=(capacity);;
  object-lock)
   if [[ -z ${TEST_VERSITYGW:-} ]];then continue;fi
   [[ "$TEST_VERSITYGW" = /* && -x "$TEST_VERSITYGW" ]]
   extra=(--memory=1g -v "$TEST_VERSITYGW:/vgw:ro");;
  account-incremental|account-powerloss|account-scale) mode=("${suite#account-}");suite=account-recovery;;
 esac
 if [[ "$suite" == mail-* ]];then extra=(--memory=768m --hostname lab.example.test --add-host lab.example.test:127.0.0.1);fi
 if [[ "$suite" == storage && -n ${TEST_RCLONE:-} ]];then
  [[ "$TEST_RCLONE" = /* && -x "$TEST_RCLONE" ]]
  extra=(-v "$TEST_RCLONE:/rclone:ro")
 fi
 docker run --rm --platform linux/amd64 --network none ${extra[@]+"${extra[@]}"} \
   -v "$TEST_LINUX_RESTIC:/restic:ro" -v "$temp/suite:/suite:ro" \
   -v "$temp/thebackup-0.1.0/thebackup:/thebackup:ro" -v "$bundle:/bundle:ro" \
   -v "$PWD/packaging:/packaging:ro" -v "$PWD/tests:/tests:ro" \
   thebackup-test:local bash "/tests/$suite.sh" ${mode[@]+"${mode[@]}"}
done
if [[ ${TEST_ALMA_CRON:-} = 1 ]]; then
 docker build --platform linux/amd64 -t thebackup-alma-cron:local - < tests/Dockerfile.cron-alma
 docker run --rm --platform linux/amd64 --network none --security-opt=no-new-privileges \
   -v "$TEST_LINUX_RESTIC:/restic:ro" -v "$temp/thebackup-0.1.0/thebackup:/thebackup:ro" \
   -v "$PWD/tests:/tests:ro" thebackup-alma-cron:local bash /tests/cron.sh
fi
TEST_LINUX_RESTIC="$TEST_LINUX_RESTIC" TEST_THEBACKUP="$temp/thebackup-0.1.0/thebackup" bash tests/recovery.sh
TEST_LINUX_RESTIC="$TEST_LINUX_RESTIC" TEST_THEBACKUP="$temp/thebackup-0.1.0/thebackup" bash tests/recovery.sh history
for format in maildir mdbox; do
 docker run --rm --platform linux/amd64 --network none \
  --memory=768m --hostname lab.example.test --add-host lab.example.test:127.0.0.1 -e RECEIPT_FORMAT="$format" \
  -v "$TEST_LINUX_RESTIC:/restic:ro" -v "$temp/thebackup-0.1.0/thebackup:/thebackup:ro" \
  -v "$PWD/tests:/tests:ro" thebackup-test:local bash /tests/mail.sh
done
if [[ -n ${TEST_RCLONE:-} ]]; then
 [[ "$TEST_RCLONE" = /* && -x "$TEST_RCLONE" ]]
 docker run --rm --platform linux/amd64 --network none \
   -v "$TEST_LINUX_RESTIC:/restic:ro" -v "$temp/suite:/suite:ro" \
   -v "$TEST_RCLONE:/rclone:ro" -v "$PWD/tests:/tests:ro" \
   thebackup-test:local bash /tests/s3.sh
fi
TEST_LINUX_RESTIC="$TEST_LINUX_RESTIC" TEST_THEBACKUP="$temp/thebackup-0.1.0/thebackup" bash tests/clone.sh
