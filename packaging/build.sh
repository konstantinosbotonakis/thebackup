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
cp packaging/restic.mod "$work/restic.mod"
cp packaging/restic.sum "$work/restic.sum"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -o "$pkg/thebackup" .
cp packaging/install.json "$work/ui/"
cp panel/icon.svg "$work/ui/thebackup.svg"
if tar --version | grep -q bsdtar;then rootowned=(--no-xattrs --uid 0 --gid 0 --uname root --gname root);else rootowned=(--owner=root:0 --group=root:0);fi
tar "${rootowned[@]}" -czf "$pkg/plugin.tar.gz" -C "$work/ui" install.json thebackup.svg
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
# The backup engine is restic, built from its published source. install.sh gets
# exactly this file, so a different build stops here.
engine=dist/restic-linux-amd64
engine_sum=426c9f343d03c92593a9f22224faafe2d3ae6f1b6b217bedc6340cc27f4285c9
if [[ ! -f $engine ]];then bash packaging/restic.sh;fi
echo "$engine_sum  $engine" | shasum -a 256 -c - >/dev/null
cp "$engine" "$pkg/restic"
go version -m "$engine" | awk '$1=="dep"{print $2}' | sort -u | GOWORK=off GOTOOLCHAIN=$(sed -n 's/^export GOTOOLCHAIN=\([^ ]*\).*/\1/p' packaging/restic.sh) \
  xargs go list -mod=mod -modfile="$work/restic.mod" -m -f '{{.Path}} {{.Dir}}' >"$work/modules"
while read -r module dir;do
  found=
  for file in "$dir"/{LICENSE,LICENCE,COPYING,NOTICE}*;do
    if [[ -f $file ]];then found=1;printf '===== %s %s\n\n' "$module" "${file##*/}";cat "$file";echo;fi
  done
  if [[ -z $found ]];then echo "No licence found for $module" >&2;exit 1;fi
done <"$work/modules" >"$pkg/LICENSES-restic.txt"
[[ $(wc -l <"$work/modules") -gt 50 ]]
cp LICENSE packaging/{exim-incoming.conf,install.sh,uninstall.sh,panel.pl,thebackup.conf,thebackup.service} brand/thebackup.png "$pkg/"
echo "$version" >"$pkg/version"
(cd "$pkg" && shasum -a 256 ./* >SHA256SUMS)
# Unpacked files belong to root, never to a user who happens to have our number.
archive=thebackup-$version-linux-amd64.tar.gz
tar "${rootowned[@]}" -czf "dist/$archive" -C "$work" "thebackup-$version"
(cd dist && shasum -a 256 "$archive" >"$archive.sha256")
