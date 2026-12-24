#!/bin/bash
# Build on Docker's native architecture. Alpine's minimal Pure-FTPd
# package omits quota support even though pure-pw accepts a quota.
set -euo pipefail
cd "$(dirname "$0")/.."
temp=$(mktemp -d)
trap 'rm -rf -- "$temp"' EXIT
arch=$(docker version --format '{{.Server.Arch}}')
[[ $arch = amd64 || $arch = arm64 ]]
# Source digest published by Alpine 3.23 in community/pure-ftpd/APKBUILD.
archive=pure-ftpd-1.0.52.tar.gz
curl -fsSL "https://distfiles.alpinelinux.org/distfiles/v3.23/$archive" -o "$temp/$archive"
(cd "$temp" && printf '%s  %s\n' 'd3aa87e0e9beca464f5dc23ea86835ba42a8bb57120e8c0a4cd975925aed850a442766c1ef605e563d6c61a37967b4f283ababb991493327ce6f0a1749aae01a' "$archive" | shasum -c -)
docker build --platform "linux/$arch" -t thebackup-ftp-quota:local -f - "$temp" <<'DOCKER'
FROM alpine:3.23 AS builder
RUN apk add --no-cache build-base openssl-dev
COPY pure-ftpd-1.0.52.tar.gz /tmp/
RUN cd /tmp && tar xzf pure-ftpd-1.0.52.tar.gz && cd pure-ftpd-1.0.52 && ./configure --prefix=/usr --with-quotas --with-puredb --with-tls --sysconfdir=/etc >/dev/null && make -s -j 4
FROM alpine:3.23
RUN apk add --no-cache openssl bash curl perl coreutils
COPY --from=builder /tmp/pure-ftpd-1.0.52/src/pure-ftpd /usr/sbin/
COPY --from=builder /tmp/pure-ftpd-1.0.52/src/pure-pw /usr/bin/
DOCKER
export CGO_ENABLED=0 GOOS=linux GOARCH="$arch"
go build -trimpath -buildvcs=false -o "$temp/thebackup" .
GOTOOLCHAIN=go1.27.5 GOWORK=off go build -modfile=packaging/restic.mod -mod=readonly \
  -trimpath -buildvcs=false -o "$temp/restic" github.com/restic/restic/cmd/restic
docker run --rm --platform "linux/$arch" --network none \
  -v "$temp/restic:/restic:ro" -v "$temp/thebackup:/thebackup:ro" -v "$PWD/tests:/tests:ro" \
  thebackup-ftp-quota:local bash /tests/pure-ftpd.sh
