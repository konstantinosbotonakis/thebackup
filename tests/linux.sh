#!/bin/bash
# Tests in containers without a network.
#
#   bash tests/linux.sh              all of them
#   bash tests/linux.sh dns queue    only these
#   bash tests/linux.sh --list       their names
#   bash tests/linux.sh --part 2/8   the second of eight similar parts
#
# TEST_JOBS sets how many run side by side, 4 by default. Each one writes its
# output to dist/test-logs.
set -euo pipefail
cd "$(dirname "$0")/.."

# Slowest first, so that parts and parallel runs end at about the same time.
all=(install-faults install-alma mail-rules deleted deleted-changes orphan-retention recovery-history database-users mail-mdbox queue suspended recovery ftp ssl
 orphan-sftp forwarders orphan-absent mail-maildir mail-restrictions storage bringback archives monitor linked-jobs
 plans location bringback-refuse groups databases account-incremental panels reseller switch-mysql-myisam switch-mysql dns cron mail-pages
 hooks switch-mariadb-myisam switch-mariadb choose job-hooks account-scale account-recovery history-batch postgres mail-filter object-lock
 storage-capacity upkeep pilot damaged renamed mfa filter-library account-powerloss sftp conditions files mail-scale clone ftp-quota
 switch-postgres switch-postgres-10 activity fairness answers cron-alma group-scale install mail-alerts s3 history-scale root-files)

# Run a program in the test image. Programs that a suite needs go into options.
options=(--pull=never)
lab(){
 docker run --rm --platform linux/amd64 --network none "${options[@]}" \
  -v "$TEST_LINUX_RESTIC:/restic:ro" -v "$TEST_THEBACKUP:/thebackup:ro" -v "$TEST_WORK/suites:/suites:ro" \
  -v "$TEST_BUNDLE:/bundle:ro" -v "$PWD/packaging:/packaging:ro" -v "$PWD/tests:/tests:ro" "${image:-thebackup-test:local}" "$@"
}
suite(){ lab bash "/tests/$1.sh" "${@:2}"; }

run(){
 case $1 in
  storage*|s3) options+=(-v "$PWD/dist/rclone:/rclone:ro");;
  object-lock) options+=(--memory=1g -v "$PWD/dist/versitygw:/vgw:ro");;
  files) options+=(--tmpfs /home/carol:size=3m,mode=0755);;
  location) options+=(--cap-add=NET_ADMIN);;
  answers) options+=(-e TEST_ANSWERS=1 --tmpfs /etc/thebackup --tmpfs /var/lib/thebackup);;
  mail-*) options+=(--memory=768m --hostname lab.example.test --add-host lab.example.test:127.0.0.1);;
 esac
 case $1 in
  recovery|clone|databases|database-users|group-scale|mail-scale|ftp-quota) bash "tests/$1.sh";;
  recovery-history) bash tests/recovery.sh history;;
  postgres) bash tests/postgres-run.sh;;
  switch-postgres) TEST_DATABASE_SWITCH=1 bash tests/postgres-run.sh;;
  switch-postgres-10) TEST_DATABASE_SWITCH=1 TEST_POSTGRES=10 bash tests/postgres-run.sh;;
  switch-mariadb) TEST_DATABASE_SWITCH=1 TEST_IMAGES=mariadb:10.11 bash tests/database-users.sh;;
  switch-mysql) TEST_DATABASE_SWITCH=1 TEST_IMAGES=mysql:8.0 bash tests/database-users.sh;;
  switch-mariadb-myisam) TEST_TABLES=MyISAM TEST_DATABASE_SWITCH=1 TEST_IMAGES=mariadb:10.11 bash tests/database-users.sh;;
  switch-mysql-myisam) TEST_TABLES=MyISAM TEST_DATABASE_SWITCH=1 TEST_IMAGES=mysql:8.0 bash tests/database-users.sh;;
  cron-alma)
   image=thebackup-alma-cron:local
   docker build --platform linux/amd64 -t "$image" - <tests/Dockerfile.cron-alma
   options+=(--security-opt=no-new-privileges)
   suite cron;;
  install-alma)
   image=thebackup-alma-cron:local
   docker build --platform linux/amd64 -t "$image" - <tests/Dockerfile.cron-alma
   suite install-faults 7;;
  mail-maildir|mail-mdbox) options+=(-e "RECEIPT_FORMAT=${1#mail-}");suite mail;;
  orphan-retention) suite history-host orphan;;
  orphan-absent) suite history-host absent;;
  orphan-sftp) suite history-host orphan-sftp;;
  account-incremental|account-powerloss|account-scale) suite account-recovery "${1#account-}";;
  bringback-refuse) suite bringback refuse;;
  deleted-changes) suite deleted changes;;
  storage-capacity) suite storage capacity;;
  filter-library) suite groups filters;;
  activity) suite monitor activity;;
  history-batch) suite hooks history-batch;;
  job-hooks) suite hooks whole;;
  linked-jobs) suite hooks linked;;
  answers) suite go service TestAnswers;suite go service TestRightsDuringRequest;;
  root-files) for t in 'service TestVaultFileIntegrity' 'service TestHookVaultImport' 'service TestOrphanClaim' 'service TestNewsSurvivesRestart' 'service TestDamagedHistoryNeverExpires' 'storage TestStoragePolicyFile';do suite go ${t/ */} ${t/* /};done;;
  *) suite "$1";;
 esac
}

# fetch NAME SHA256 URL PATH-IN-ARCHIVE keeps one program in dist.
fetch(){
 if [[ -x dist/$1 ]];then return;fi
 curl -fsSL "$3" -o "$TEST_WORK/$1.archive"
 echo "$2  $TEST_WORK/$1.archive" | shasum -a 256 -c -
 case $3 in *.zip) unzip -p "$TEST_WORK/$1.archive" "$4";;*) tar -xzOf "$TEST_WORK/$1.archive" "$4";;esac >"$TEST_WORK/$1"
 chmod 755 "$TEST_WORK/$1"
 mv "$TEST_WORK/$1" "dist/$1"
}

names=("${all[@]}")
case ${1:-} in
 "") ;;
 --list) printf '%s\n' "${all[@]}";exit;;
 --run)
  start=$SECONDS
  # A separate process keeps "set -e" working inside the test.
  if bash tests/linux.sh --direct "$2" >"dist/test-logs/$2.log" 2>&1 </dev/null;then echo "passed  $2 ($((SECONDS-start)) s)";exit;fi
  { echo "FAILED  $2 ($((SECONDS-start)) s)";tail -n 60 "dist/test-logs/$2.log" | sed 's/^/        /'; } >&2
  exit 1;;
 --direct) run "$2";exit;;
 --part)
  part=${2%/*} parts=${2#*/} names=()
  for ((i=part-1;i<${#all[@]};i+=parts));do names+=("${all[i]}");done;;
 *)
  names=("$@")
  for name in "$@";do [[ " ${all[*]} " = *" $name "* ]] || { echo "Unknown test: $name" >&2;exit 2; };done;;
esac

rm -rf dist/test-logs
mkdir -p dist/test-logs
TEST_WORK=$(mktemp -d "$PWD/dist/.tests.XXXXXX")
trap 'rm -rf -- "$TEST_WORK"' EXIT
version=$(go run . version)
mkdir "$TEST_WORK/suites"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o "$TEST_WORK/suites/" ./internal/{service,storage,job} &
bash packaging/build.sh
wait $!
tar -xzf "dist/thebackup-$version-linux-amd64.tar.gz" -C "$TEST_WORK"
case " ${names[*]} " in *' storage'*|*' s3 '*)
 fetch rclone 76e009a1d5d9325eeec3f9e0f6140c48f7b06a8cc66cec4d8ce8f1024ffa6c31 \
  https://downloads.rclone.org/v1.76.1/rclone-v1.76.1-linux-amd64.zip rclone-v1.76.1-linux-amd64/rclone;;esac
case " ${names[*]} " in *' object-lock '*)
 fetch versitygw 15b44981a0e50e3c96eaa44c416b396a12122fe3f625e71f2db1c26cf36d508e \
  https://github.com/versity/versitygw/releases/download/v1.12.0/versitygw_v1.12.0_Linux_x86_64.tar.gz versitygw_v1.12.0_Linux_x86_64/versitygw;;esac
docker build -q --platform linux/amd64 -t thebackup-test:local - <tests/Dockerfile >/dev/null
export TEST_WORK TEST_LINUX_RESTIC="$PWD/dist/restic-linux-amd64" TEST_THEBACKUP="$TEST_WORK/thebackup-$version/thebackup" \
 TEST_BUNDLE="$PWD/dist/thebackup-$version-linux-amd64.tar.gz"
if printf '%s\n' "${names[@]}" | xargs -P "${TEST_JOBS:-4}" -n 1 bash tests/linux.sh --run;then
 echo "All ${#names[@]} passed in $SECONDS s"
else
 echo 'Some tests failed. Their full output is in dist/test-logs.' >&2
 exit 1
fi
