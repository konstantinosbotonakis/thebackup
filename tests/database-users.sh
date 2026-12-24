#!/bin/bash
# Start a dedicated database server per engine. Only the Unix socket is
# shared with the lab client. Neither container can reach other systems.
set -euo pipefail
cd "$(dirname "$0")/.."
temp=$(mktemp -d)
cleanup(){
 if [[ -n ${server:-} ]];then docker stop -t 10 "$server" >/dev/null;fi
 if [[ -n ${socket:-} ]];then docker volume rm "$socket" >/dev/null;fi
 rm -rf -- "$temp"
}
trap cleanup EXIT
export GOOS=linux CGO_ENABLED=0
client=mariadb:10.11
GOARCH=$(docker image inspect "$client" --format '{{.Architecture}}')
export GOARCH
go build -trimpath -buildvcs=false -o "$temp/thebackup" .
GOTOOLCHAIN=go1.27.5 GOWORK=off go build -modfile=packaging/restic.mod -mod=readonly \
 -trimpath -buildvcs=false -o "$temp/restic" github.com/restic/restic/cmd/restic
for image in mariadb:10.11 mysql:8.0;do
 arch=$(docker image inspect "$image" --format '{{.Architecture}}')
 socket=$(docker volume create)
 server=$(docker run --network none --rm --platform "linux/$arch" -d --entrypoint /bin/bash -v "$socket:/run/mysqld" "$image" -ec '
  test ! -e /tmp/grants
  mkdir /tmp/grants
  chown mysql:mysql /tmp/grants /run/mysqld
  if command -v mariadbd >/dev/null;then
   mariadb-install-db --user=mysql --datadir=/tmp/grants >/tmp/init.log 2>&1
   exec mariadbd --user=mysql --datadir=/tmp/grants --skip-networking --socket=/run/mysqld/mysqld.sock
  else
   mysqld --initialize-insecure --user=mysql --datadir=/tmp/grants >/tmp/init.log 2>&1
   exec mysqld --user=mysql --datadir=/tmp/grants --skip-networking --socket=/run/mysqld/mysqld.sock
  fi')
 echo "Testing account-scoped grants on $image"
 docker run --rm --platform "linux/$GOARCH" --network none -e TEST_PERFORMANCE="${TEST_PERFORMANCE:-0}" --entrypoint /bin/bash \
    -v "$socket:/run/mysqld" -v "$temp/thebackup:/thebackup:ro" -v "$temp/restic:/restic:ro" -v "$PWD/tests:/tests:ro" \
    "$client" /tests/db-users-lab.sh
 docker stop -t 10 "$server" >/dev/null
 unset server
 docker volume rm "$socket" >/dev/null
 unset socket
done
