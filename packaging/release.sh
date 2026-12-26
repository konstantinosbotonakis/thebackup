#!/bin/bash
# Publish the version in internal/system/files.go as a GitHub release. Run it on a clean,
# pushed main branch after the tests have passed.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(go run . version)
[[ $(git branch --show-current) = main && -z $(git status --porcelain --untracked-files=no) ]] || { echo 'Commit everything on main first.' >&2;exit 1; }
git fetch -q origin main
[[ $(git rev-parse HEAD) = $(git rev-parse origin/main) ]] || { echo 'Push main first.' >&2;exit 1; }
tested=$(gh run list --workflow Tests --commit "$(git rev-parse HEAD)" --limit 1 --json conclusion --jq '.[].conclusion')
[[ $tested = success ]] || { echo "The tests on GitHub have not passed for this commit: ${tested:-no result yet}" >&2;exit 1; }
[[ -s ${1:?Give the file with the release notes} ]]
bash packaging/build.sh
out=$(mktemp -d "$PWD/dist/.release.XXXXXX")
trap 'rm -rf -- "$out"' EXIT
cp "dist/thebackup-$version-linux-amd64.tar.gz" "$out/thebackup-linux-amd64.tar.gz"
(cd "$out" && shasum -a 256 thebackup-linux-amd64.tar.gz >thebackup-linux-amd64.tar.gz.sha256)
gh release create "v$version" --target "$(git rev-parse HEAD)" --title "TheBackup $version" --notes-file "$1" "$out"/*
