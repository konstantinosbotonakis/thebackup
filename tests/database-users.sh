#!/bin/bash
# Start a dedicated database server per engine. Only the Unix socket is
# shared with the lab client. Neither container can reach other systems.
set -euo pipefail
cd "$(dirname "$0")/.."
temp=$(mktemp -d)
server=
socket=
remove_engine(){
 # Wait for the container to detach the socket before removing the volume.
 if [[ -n $server ]];then
  docker stop -t 10 "$server" >/dev/null
  docker container rm --volumes "$server" >/dev/null
  server=
 fi
 if [[ -n $socket ]];then
  docker volume rm "$socket" >/dev/null
  socket=
 fi
}
trap 'rm -rf -- "$temp"; remove_engine' EXIT
export GOOS=linux CGO_ENABLED=0
client=mariadb:10.11
images=${TEST_IMAGES:-mariadb:10.11 mysql:8.0}
# The format of tables that do not name one.
format=${TEST_TABLES:-InnoDB}
for image in "$client" $images;do
 if ! docker image inspect "$image" >/dev/null 2>&1;then docker pull -q "$image";fi
done
GOARCH=$(docker image inspect "$client" --format '{{.Architecture}}')
export GOARCH
go build -trimpath -buildvcs=false -o "$temp/thebackup" .
GOTOOLCHAIN=go1.27.5 GOWORK=off go build -modfile=packaging/restic.mod -mod=readonly \
 -trimpath -buildvcs=false -o "$temp/restic" github.com/restic/restic/cmd/restic
# Name one image in TEST_IMAGES to run the two side by side.
for image in $images;do
 arch=$(docker image inspect "$image" --format '{{.Architecture}}')
 socket=$(docker volume create)
 server=$(docker run --network none --platform "linux/$arch" -d --entrypoint /bin/bash -v "$socket:/run/mysqld" "$image" -ec '
  test ! -e /tmp/grants
  mkdir /tmp/grants
  chown mysql:mysql /tmp/grants /run/mysqld
  # The client cannot reach the files. It asks for a damaged table by name.
  while sleep .2;do
   if test -s /run/mysqld/damage;then
    truncate -s 3 "/tmp/grants/$(cat /run/mysqld/damage).MYD"
    rm /run/mysqld/damage
   fi
  done &
  if command -v mariadbd >/dev/null;then
   mariadb-install-db --user=mysql --datadir=/tmp/grants >/tmp/init.log 2>&1
   exec mariadbd --user=mysql --datadir=/tmp/grants --skip-networking --socket=/run/mysqld/mysqld.sock "$@"
  else
   mysqld --initialize-insecure --user=mysql --datadir=/tmp/grants >/tmp/init.log 2>&1
   exec mysqld --user=mysql --datadir=/tmp/grants --skip-networking --socket=/run/mysqld/mysqld.sock "$@"
  fi' server "--default-storage-engine=$format")
 echo "Testing account-scoped grants on $image with $format tables"
 docker run --rm --platform "linux/$GOARCH" --network none -e TEST_DATABASE_SWITCH="${TEST_DATABASE_SWITCH:-0}" -e TEST_PERFORMANCE="${TEST_PERFORMANCE:-0}" -e TEST_TABLES="$format" --entrypoint /bin/bash \
    -v "$socket:/run/mysqld" -v "$temp/thebackup:/thebackup:ro" -v "$temp/restic:/restic:ro" -v "$PWD/tests:/tests:ro" \
    "$client" /tests/db-users-lab.sh
 remove_engine
done
