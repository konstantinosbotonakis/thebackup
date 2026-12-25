#!/bin/bash
# Sourced in a fresh storage.sh container with loopback-only services.
set -Eeuo pipefail
test -e /.dockerenv && test -d /lab && test -f /etc/thebackup/alice.json
trap 'echo "capacity assertion failed at line $LINENO"' ERR
mkdir -p /srv/ssh
volume(){
 printf '{"Action":"storageCapacity","Destination":"%s","Approval":"%s"}' "$1" "$(version "$1")"
}
measure(){
 local v account=${2:-alice}
 v=$(storage |LABEL="$1" ACCOUNT="$account" perl -MJSON::PP -0777 -ne '
 my ($r)=grep {$_->{Account} eq $ENV{ACCOUNT} && $_->{Label} eq $ENV{LABEL}} @{decode_json($_)->{Storage}{Repositories}};
 die unless length($r->{Version})==64;
 print $r->{Version};')
 printf '{"Action":"storageCapacity","Account":"%s","Target":"%s","Approval":"%s"}' "$account" "$1" "$v"
}
budget(){
 local request
 request=$(policy "$1" "$2" "$3" 0 2 "${5:-$1}")
 printf %s "$request"|BUDGET="$4" perl -MJSON::PP -0777 -ne 'my $d=decode_json($_);$d->{Profile}{BudgetMiB}=0+$ENV{BUDGET};print encode_json($d);'
}
no_secrets(){
 if grep -Eq 'AWS_|/root/|tenant-secret' "$1";then exit 1;fi
 if [[ -n ${secret:-} ]] && grep -qF "$secret" "$1";then exit 1;fi
}
assert_private(){
 no_secrets "$1"
 if grep -Eq 'sftp:lab|/srv/|127[.]0[.]0[.]1' "$1";then exit 1;fi
}
check_size(){
 local total available block
 read -r total available block < <(stat -f -c '%b %a %S' /srv/ssh)
 TOTAL="$((total*block))" FREE="$((available*block))" PARENT="$1" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Capacity};die unless $d->{Total}==$ENV{TOTAL} && abs($d->{Available}-$ENV{FREE})<512*1024*1024 &&
  $d->{Used}+$d->{Available}==$d->{Total} && !!$d->{Parent}==$ENV{PARENT} && $d->{Checked};' /lab/volume
 assert_private /lab/volume
}
ctl root "$(policy ssh '' active 100 2)" >/dev/null
ctl root "$(policy daily ssh active 100 3 ssh)" >/dev/null
ctl root "$(volume ssh)" >/lab/volume
check_size 0
ctl root "$(volume daily)" >/lab/volume
check_size 1
test ! -e /srv/ssh/thebackup-daily
request=$(volume daily)
for actor in bob alice partner;do deny ctl "$actor" "$request";done
deny ctl root '{"Action":"storageCapacity","Destination":"sftp:lab:/srv/ssh"}'
deny ctl root "$(budget ssh '' active 40)"
mv /root/.ssh/known_hosts /lab/verified
deny ctl root "$request"
deny attach daily nohost
test ! -e /root/.ssh/known_hosts
test ! -e /srv/ssh/thebackup-daily
mv /lab/verified /root/.ssh/known_hosts
echo 'PASS: remote space matches statfs, child preview is read-only, strict host verification and operator isolation'
attach daily mirror >/dev/null
ctl root "$(volume daily)" >/lab/volume
check_size 0
ctl root "$(measure mirror)" >/lab/volume
check_size 0
stale=$(measure mirror)
ctl root "$(policy ssh '' disabled 100 2)" >/dev/null
deny ctl root "$stale"
deny ctl root "$(volume daily)"
deny ctl root "$(measure mirror)"
deny inspect mirror
ctl root "$(policy ssh '' active 100 2)" >/dev/null
if test -x /rclone;then
 ctl root "$(budget cloud '' active 2)" >/dev/null
 ctl root "$(budget cloudstore cloud active 3 cloud)" >/dev/null
 attach cloudstore object >/dev/null
fi
# Capacity browser fixture ready
run backup
first=$(thebackup points alice mirror |perl -MJSON::PP -0777 -ne 'my $d=decode_json($_);die unless @$d==1;print $d->[0]{ID}')
if perl -MJSON::PP -0777 -ne 'my $d=decode_json($_)->{Capacity};exit($d->{Used}*100>=$d->{Total}?0:1)' /lab/volume;then
 ctl root "$(policy ssh '' active 1 2)" >/dev/null
 ctl root "$(volume daily)"|grep -q '"AtLimit":true'
 deny ctl root '{"Action":"enrol","Account":"bob","Destination":"daily"}'
 test ! -f /etc/thebackup/bob.json
 run backup Partial
 [[ $status == *'disk limit'* ]]
 test "$(thebackup points alice mirror |perl -MJSON::PP -0777 -ne 'print scalar @{decode_json($_)}')" = 1
 copy=$(thebackup recover alice "$first" mirror)
 grep -qx 'alice data' "$copy/homedir/account"
 ctl root "$(policy ssh '' active 100 2)" >/dev/null
 run sync
 inspect mirror|grep -q '"Points":2'
 echo 'PASS: inherited SFTP threshold stopped enrolment and copying, preserved recovery and resumed after adjustment'
fi
ctl root "$(policy ssh '' readonly 100 2)" >/dev/null
ctl root "$(volume daily)" >/lab/volume
check_size 0
ctl root "$(policy ssh '' active 100 2)" >/dev/null
if ! test -x /rclone;then exit 0;fi
cloud=$(find /srv/cloud/thebackup/hosts/thebackup-cloudstore -name config -type f -print -quit)
cloud=$(dirname "$cloud")
test -n "$cloud" && test -f "$cloud/config"
mkdir "$cloud/extra" "$cloud-sibling"
truncate -s 67108864 "$cloud-sibling/tenant-secret"
perl -e 'for my $i (1..1005){open my $f,">","$ARGV[0]/extra/part-$i" or die;print $f "sample";close $f or die}' "$cloud"
expected(){
 find "${1:-$cloud}" -type f -print0 |xargs -0 stat -c '%s' |awk '{n++;s+=$1} END{print n,s}'
}
# The test creates objects directly on disk. The emulator has to drop its
# directory cache before it lists them, which takes a while on a busy computer.
relist(){
 local n
 for n in {1..20};do
  kill -HUP "$server"
  sleep .4
  ctl root "$(measure "$2" "${3:-alice}")" >/lab/objects
  if grep -q "\"Used\":$1[,}]" /lab/objects;then return;fi
 done
 echo "expected $1 bytes: $(cat /lab/objects)"
}
check_objects(){
 local count total
 read -r count total < <(expected)
 relist "$total" object
 COUNT="$count" TOTAL="$total" LIMITED="$1" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Capacity};
 die "count $d->{Objects}/$ENV{COUNT} size $d->{Used}/$ENV{TOTAL} limit $d->{AtLimit}/$ENV{LIMITED}" unless $d->{Objects}==$ENV{COUNT} && $d->{Objects}>1000 && $d->{Used}==$ENV{TOTAL} && !$d->{Total} && !!$d->{AtLimit}==$ENV{LIMITED};
 ' /lab/objects
 assert_private /lab/objects
}
check_objects 0
for actor in alice partner bob;do deny ctl "$actor" "$(measure object)";done
deny ctl root "$(volume cloudstore)"
old=$(measure object)
ctl root "$(budget cloud '' active 1)" >/dev/null
deny ctl root "$old"
truncate -s 1048576 "$cloud/extra/budget"
check_objects 1
before=$(inspect object|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{StorageCheck}{Points}')
run backup Partial
[[ $status = *'Primary backup saved.'*'object storage budget'*'Sync copies.'* ]]
inspect object|BEFORE="$before" perl -MJSON::PP -0777 -ne 'die unless decode_json($_)->{StorageCheck}{Points}==$ENV{BEFORE}'
first=$(thebackup points alice object|perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{ID}')
copy=$(thebackup recover alice "$first" object)
grep -qx 'alice data' "$copy/homedir/account"
echo 'PASS: authenticated multi-page S3 counts and sizes, sibling prefix excluded, stricter budget enforced without blocking recovery'
ctl root "$(budget cloud '' active 2)" >/dev/null
run sync
stop
start
check_objects 0
inspect object|BEFORE="$before" perl -MJSON::PP -0777 -ne 'die unless decode_json($_)->{StorageCheck}{Points}==$ENV{BEFORE}+1'
ctl root "$(budget cloud '' disabled 2)" >/dev/null
deny ctl root "$(measure object)"
ctl root "$(budget cloud '' active 2)" >/dev/null
# Check writes to existing primaries as well as pre-enrolment and replication.
restore_first(){
 local point folder
 point=$(thebackup points "$1"|perl -MJSON::PP -0777 -ne 'my $d=decode_json($_);die unless @$d==1;print $d->[0]{ID}')
 folder=$(thebackup recover "$1" "$point")
 grep -qx "$1 data" "$folder/homedir/account"
}
cp /etc/thebackup/alice.env /etc/thebackup/partner.env
ctl root '{"Action":"enrol","Account":"bob","Destination":"ssh"}' >/dev/null
ctl root '{"Action":"enrol","Account":"partner","Destination":"cloud"}' >/dev/null
run backup Completed bob
run backup Completed partner
calls=$(wc -l </lab/captures)
mv /root/.ssh/known_hosts /lab/verified
run backup Failed bob
[[ $status = *'Could not verify storage usage'* ]]
mv /lab/verified /root/.ssh/known_hosts
truncate -s 3100000 /srv/cloud/thebackup/hosts/partner/test-budget
relist "$(expected /srv/cloud/thebackup/hosts/partner|cut -d' ' -f2)" '' partner
run backup Failed partner
[[ $status = *'object storage budget'* ]]
test "$calls" = "$(wc -l </lab/captures)"
restore_first partner
restore_first bob
ctl root "$(budget cloud '' active 4)" >/dev/null
run backup Completed partner
run backup Completed bob
test "$(wc -l </lab/captures)" = "$((calls+2))"
echo 'PASS: SFTP and S3 primaries blocked before packaging, restored their own files and resumed independently'
kill "$server"
wait "$server" || test $? = 143
unset server
deny ctl root "$(measure object)"
run sync Partial
inspect mirror|grep -q '"Pinned":true'
# Administrators see where backups are saved, never how to sign in there.
storage >/lab/response
no_secrets /lab/response
for actor in alice partner bob;do deny ctl "$actor" '{"Action":"storage"}';done
assert_private /lab/service.log
echo 'PASS: recovery after restart, disabled policy, S3 outage, healthy mirror isolation and redacted results'
