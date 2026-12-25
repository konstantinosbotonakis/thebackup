#!/bin/bash
# Run only disposable Unix-socket databases. No host database mounts,
# ports, production settings or cloud credentials are used.
set -euo pipefail
cd "$(dirname "$0")/.."
temp=$(mktemp -d)
trap 'rm -rf -- "$temp"' EXIT
for image in mariadb:10.11 mysql:8.0; do
 if ! docker image inspect "$image" >/dev/null 2>&1; then docker pull "$image"; fi
 arch=$(docker image inspect "$image" --format '{{.Architecture}}')
 [[ $arch = amd64 || $arch = arm64 ]]
 export CGO_ENABLED=0 GOOS=linux GOARCH="$arch"
 mkdir -p "$temp/suites"
 go test -c -o "$temp/suites/" ./internal/database
 mounts=(-v "$temp/suites:/suites:ro" -v "$PWD/tests:/tests:ro")
 script=database-client
 if [[ "$image" = mariadb:* ]]; then
   script=database-queue
   go build -trimpath -buildvcs=false -o "$temp/thebackup" .
   GOTOOLCHAIN=go1.27.5 GOWORK=off go build -modfile=packaging/restic.mod -mod=readonly \
     -trimpath -buildvcs=false -o "$temp/restic" github.com/restic/restic/cmd/restic
   mounts+=(-v "$temp/thebackup:/thebackup:ro" -v "$temp/restic:/restic:ro")
 fi
 printf 'Testing %s on linux/%s\n' "$image" "$arch"
 docker run --rm --platform "linux/$arch" --network none --entrypoint /bin/bash \
   "${mounts[@]}" "$image" "/tests/$script.sh"
done
