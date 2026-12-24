#!/bin/bash
# Compare complete mail storage with a filtered capture in a disposable
# container. Both mail formats hold the same synthetic message population.
set -euo pipefail
cd "$(dirname "$0")/.."
temp=$(mktemp -d)
trap 'rm -rf -- "$temp"' EXIT
arch=$(docker version --format '{{.Server.Arch}}')
[[ $arch = amd64 || $arch = arm64 ]]
export CGO_ENABLED=0 GOOS=linux GOARCH="$arch"
go build -trimpath -buildvcs=false -o "$temp/thebackup" .
GOTOOLCHAIN=go1.27.5 GOWORK=off go build -modfile=packaging/restic.mod -mod=readonly \
 -trimpath -buildvcs=false -o "$temp/restic" github.com/restic/restic/cmd/restic
docker build --platform "linux/$arch" -t thebackup-mail-scale:local - < tests/Dockerfile
docker run --network none --rm --platform "linux/$arch" --memory=1g -i \
 --hostname lab.example.test --add-host lab.example.test:127.0.0.1 \
 -v "$temp/restic:/restic:ro" -v "$temp/thebackup:/thebackup:ro" -v "$PWD/tests:/tests:ro" \
 thebackup-mail-scale:local bash -s <<'LAB'
source /tests/mail-lab.sh
doveadm mailbox create -u "$shop" -s INBOX.Trash INBOX.Sales
domain=/home/alice/mail/example.test
cd "$domain"
perl -e '
 for my $i (1..4000) {
  my $folder=$i%2?"Sales":"Trash";
  open my $msg,">","shop/.$folder/new/1700000000.M$i.lab" or die;
  print $msg "From: lab\@example.test\nMessage-ID: <sample-$i\@example.test>\nSubject: $folder $i\n\n",("Order $i, $folder, sample body\n"x64);
  close $msg or die;
 }'
chown -R alice:alice shop
doveadm backup -u "$shop" -p mailbox_list_layout=fs "mdbox:$domain/history"
test "$(doveadm search -u "$shop" all|wc -l)" = 4004

# Hash every retained RFC 822 message independently of its storage format.
inventory(){
 perl -MJSON::PP -MDigest::SHA=sha256_hex -0777 -ne '
 my @hashes;
 for (@{decode_json($_)}) {
  die unless length($_->{text})>0;
  push @hashes,sha256_hex($_->{text});
 }
 die unless @hashes==2004;
 print "$_\n" for sort @hashes;'
}
doveadm -f json fetch -u "$shop" text NOT mailbox INBOX.Trash |inventory >/lab/expected
clock_ms(){ date +%s%3N; }
for exclude in false true;do
 plan=$(ctl root "$(printf '{"Account":"alice","Action":"savePlan","Plan":{"Name":"Exclude junk %s","Scope":{"Parts":["mail"],"ExcludeJunk":%s}}}' "$exclude" "$exclude")"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[-1]{ID}')
 start=$(clock_ms)
 ctl root "$(printf '{"Account":"alice","Action":"backup","PlanID":"%s"}' "$plan")" >/dev/null
 waitjob Completed
 elapsed=$(($(clock_ms)-start))
 read -r point bytes <<<"$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'my $pt=decode_json($_)->{State}{Points}[0];print "$pt->{ID} $pt->{Bytes}"')"
 printf 'ExcludeJunk=%s, capture %d ms, logical size %d bytes\n' "$exclude" "$elapsed" "$bytes"
 if test "$exclude" = false;then full=$bytes;else test "$bytes" -lt "$full";fi
done
start=$(clock_ms)
tree=$(thebackup recover alice "$point")
printf 'Verified tree restore %d ms\n' "$(($(clock_ms)-start))"
mv "$tree/homedir/mail/example.test" /tmp/restored
chown -R alice:alice /tmp/restored
for user in shop history;do
 driver=maildir;layout=maildir++
 if [[ $user == history ]];then driver=mdbox;layout=fs;fi
 su -s /bin/sh alice -c "doveadm -O -o mail_driver=$driver -o mailbox_list_layout=$layout -o mail_path=/tmp/restored/$user -o mail_home=/tmp/restored -f json fetch --no-userdb-lookup text all" |inventory >/lab/actual
 cmp /lab/expected /lab/actual
done
test "$(doveadm search -u "$shop" all |wc -l)" = 4004
echo 'PASS: 4,008 retained messages matched the source byte for byte across Maildir and mdbox'
LAB
