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
# Without debug data (-w) the program is a quarter smaller. The service log still
# shows the file and line of a fault.
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags=-w -o "$pkg/thebackup" .
cp packaging/install.json "$work/ui/"
cp panel/icon.svg "$work/ui/thebackup.svg"
if tar --version | grep -q bsdtar;then rootowned=(--no-xattrs --uid 0 --gid 0 --uname root --gname root);else rootowned=(--owner=root:0 --group=root:0);fi
tar "${rootowned[@]}" -czf "$pkg/plugin.tar.gz" -C "$work/ui" install.json thebackup.svg
# licences PROGRAM [GO FLAGS] prints the licence of every module in a program,
# with those of the files that a module took from others.
licences(){
 local program=$1 module dir file found count=0
 shift
 while read -r module dir;do
  found=
  while IFS= read -r file;do
   found=1
   printf '===== %s %s\n\n' "$module" "${file#"$dir"/}";cat "$file";echo
  done < <(find "$dir" -type f \( -iname 'licen[cs]e*' -o -iname '*-licenses.txt' -o -iname '*-license.txt' -o -iname 'notice*' -o -iname 'copying*' \) ! -name '*.go' | LC_ALL=C sort)
  if [[ -z $found ]];then echo "No licence found for $module" >&2;return 1;fi
  count=$((count+1))
 done < <(go version -m "$program" | awk '$1=="dep"{print $2}' | sort -u | xargs go list "$@" -m -f '{{.Path}} {{.Dir}}')
 [[ $count -eq $(go version -m "$program" | awk '$1=="dep"' | wc -l) ]]
}
licences "$pkg/thebackup" >"$pkg/LICENSES-modules.txt"
# The backup engine is restic, built from its published source. install.sh gets
# exactly this file, so a different build stops here.
engine=dist/restic-linux-amd64
engine_sum=426c9f343d03c92593a9f22224faafe2d3ae6f1b6b217bedc6340cc27f4285c9
if [[ ! -f $engine ]];then bash packaging/restic.sh;fi
echo "$engine_sum  $engine" | shasum -a 256 -c - >/dev/null
cp "$engine" "$pkg/restic"
(
 export GOWORK=off GOTOOLCHAIN=$(sed -n 's/^export GOTOOLCHAIN=\([^ ]*\).*/\1/p' packaging/restic.sh)
 licences "$engine" -mod=mod -modfile="$work/restic.mod"
) >"$pkg/LICENSES-restic.txt"
[[ $(grep -c '^===== ' "$pkg/LICENSES-restic.txt") -gt 50 ]]
cp LICENSE packaging/{exim-incoming.conf,install.sh,uninstall.sh,panel.pl,thebackup.conf,thebackup.service} brand/thebackup.png "$pkg/"
echo "$version" >"$pkg/version"
(cd "$pkg" && shasum -a 256 ./* >SHA256SUMS)
# Unpacked files belong to root, never to a user who happens to have our number.
archive=thebackup-$version-linux-amd64.tar.gz
tar "${rootowned[@]}" -czf "dist/$archive" -C "$work" "thebackup-$version"
(cd dist && shasum -a 256 "$archive" >"$archive.sha256")
