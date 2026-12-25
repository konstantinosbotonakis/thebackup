#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
temp=$(mktemp -d)
trap 'rm -rf -- "$temp"' EXIT
arch=$(docker version --format '{{.Server.Arch}}')
[[ $arch = amd64 || $arch = arm64 ]]
version=${TEST_POSTGRES:-16}
image=thebackup-postgres:$version
docker build --platform "linux/$arch" --build-arg "VERSION=$version" -t "$image" - < tests/Dockerfile.postgres
export CGO_ENABLED=0 GOOS=linux GOARCH="$arch"
go build -trimpath -buildvcs=false -o "$temp/thebackup" .
GOTOOLCHAIN=go1.27.5 GOWORK=off go build -modfile=packaging/restic.mod -mod=readonly \
  -trimpath -buildvcs=false -o "$temp/restic" github.com/restic/restic/cmd/restic
docker run --network none --rm -e TEST_DATABASE_SWITCH="${TEST_DATABASE_SWITCH:-0}" -e TEST_PERFORMANCE="${TEST_PERFORMANCE:-0}" --platform "linux/$arch" --entrypoint /bin/bash \
 -v "$temp/restic:/restic:ro" -v "$temp/thebackup:/thebackup:ro" -v "$PWD/tests:/tests:ro" \
 "$image" /tests/postgres.sh
