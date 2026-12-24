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
for module in golang.org/x/sys golang.org/x/net golang.org/x/term golang.org/x/crypto golang.org/x/text; do
  cp "$(go list -m -f '{{.Dir}}' "$module")/LICENSE" "$pkg/LICENSE-x-${module##*/}"
done
for module in github.com/miekg/dns github.com/pkg/sftp github.com/kr/fs github.com/minio/md5-simd github.com/minio/minio-go/v7 github.com/klauspost/cpuid/v2; do
  dir=$(go list -m -f '{{.Dir}}' "$module")
  label=$(basename "${module%/v[0-9]}")
  cp "$dir/LICENSE" "$pkg/LICENSE-$label"
  if [[ -f $dir/NOTICE ]];then cp "$dir/NOTICE" "$pkg/NOTICE-$label";fi
  if [[ -f $dir/LICENSE.Golang ]];then cp "$dir/LICENSE.Golang" "$pkg/LICENSE-$label.Golang";fi
done
otp=$(go list -m -f '{{.Dir}}' github.com/pquerna/otp)
cp "$otp/LICENSE" "$pkg/LICENSE-otp"
cp "$otp/NOTICE" "$pkg/NOTICE-otp"
cp "$(go list -m -f '{{.Dir}}' github.com/boombuler/barcode)/LICENSE" "$pkg/LICENSE-barcode"
cp LICENSE packaging/{exim-incoming.conf,install.sh,uninstall.sh,panel.pl,thebackup.conf,thebackup.service} brand/thebackup.png "$pkg/"
(cd "$pkg" && shasum -a 256 ./* >SHA256SUMS)
tar -czf "dist/thebackup-$version-linux-amd64.tar.gz" -C "$work" "thebackup-$version"
