#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
export COPYFILE_DISABLE=1
version=$(go run . version)
mkdir -p dist
work=$(mktemp -d "$PWD/dist/.build.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
pkg="$work/thebackup-$version"
mkdir "$pkg" "$work/ui"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -o "$pkg/thebackup" .
cp packaging/install.json "$work/ui/"
cp brand/icon.svg "$work/ui/thebackup.svg"
tar -czf "$pkg/plugin.tar.gz" -C "$work/ui" install.json thebackup.svg
for module in golang.org/x/sys golang.org/x/net golang.org/x/term; do
  cp "$(go list -m -f '{{.Dir}}' "$module")/LICENSE" "$pkg/LICENSE-x-${module##*/}"
done
cp "$(go list -m -f '{{.Dir}}' github.com/miekg/dns)/LICENSE" "$pkg/LICENSE-dns"
otp=$(go list -m -f '{{.Dir}}' github.com/pquerna/otp)
cp "$otp/LICENSE" "$pkg/LICENSE-otp"
cp "$otp/NOTICE" "$pkg/NOTICE-otp"
cp "$(go list -m -f '{{.Dir}}' github.com/boombuler/barcode)/LICENSE" "$pkg/LICENSE-barcode"
cp LICENSE packaging/{exim-incoming.conf,install.sh,uninstall.sh,panel.pl,thebackup.conf,thebackup.service} brand/thebackup.png "$pkg/"
(cd "$pkg" && shasum -a 256 ./* >SHA256SUMS)
tar -czf "dist/thebackup-$version-linux-amd64.tar.gz" -C "$work" "thebackup-$version"
