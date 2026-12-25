#!/bin/bash
# Real restic data and Unix peers. Only the cPanel packager and account
# creator are stand-ins. They run in a disposable, offline Linux container.
set -Eeuo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users /var/cpanel/suspended
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner;do
 adduser -D "$u"
 printf 'USER=%s\nSTARTDATE=123\nOWNER=partner\nDNS=%s.test\n' "$u" "$u" >"/var/cpanel/users/$u"
done
mode=${1:-archive}
if [[ "$mode" = scale ]];then
 mkdir -p /home/alice/payload
 dd if=/dev/urandom of=/home/alice/payload/blob bs=1M count=64 status=none
 perl -e 'for my $i (1..4096){open my $f, ">", "/home/alice/payload/page$i" or die;print $f "sample entry $i\n"x16;}'
 (cd /home/alice/payload && sha256sum * >/lab/files.sha256)
fi
printf 'sibling\n' >/home/bob/unchanged
printf 'verified site\n' >/home/alice/index.php
printf 'mail payload\n' >/home/alice/message
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
dest="${!#}/cpmove-alice"
mkdir -p "$dest"/{homedir/public_html,homedir/mail,mysql,cp}
cp /home/alice/index.php "$dest/homedir/public_html/"
if test -d /home/alice/payload;then cp -R /home/alice/payload "$dest/homedir/public_html/";fi
cp /home/alice/message "$dest/homedir/mail/"
if test -f /lab/names;then while IFS= read -r -d '' name;do echo old >"$dest/homedir/public_html/$name";done </lab/names;ln -s $'\341\361\367' "$dest/homedir/public_html/old-link";fi
ln -s /etc/apache2/logs/domlogs/alice "$dest/homedir/access-logs"
cp /var/cpanel/users/alice "$dest/cp/alice"
echo 'SELECT 42;' >"$dest/mysql/alice_shop.sql"
SCRIPT
cat >/usr/local/cpanel/scripts/restorepkg <<'SCRIPT'
#!/bin/bash
set -eu
test -e /.dockerenv
test "$#" = 2
test "$1" = --restricted
test ! -e /var/cpanel/users/alice && test ! -e /home/alice
test "$(stat -c %U:%a "$2")" = root:600
basename "$2" >>/lab/calls
echo 'private cPanel output must stay out of responses'
if test -e /lab/uncertain;then exit 1;fi
if test -e /lab/stall;then touch /lab/handoff; sleep 60;exit 1;fi
if test -e /lab/skip;then exit 0;fi
if test -e /lab/delay;then
 touch /lab/applying
 for i in $(seq 200);do if ! test -e /lab/delay;then break;fi;sleep .1;done
fi
mkdir -m 700 /lab/incoming
tar -xf "$2" -C /lab/incoming
src=/lab/incoming/cpmove-alice
grep -qx USER=alice "$src/cp/alice"
grep -qx 'SELECT 42;' "$src/mysql/alice_shop.sql"
adduser -D -u 19438 alice
cp -R "$src/homedir/." /home/alice/
chown -R alice:alice /home/alice
sed 's/STARTDATE=123/STARTDATE=555/' "$src/cp/alice" >/var/cpanel/users/alice
SCRIPT
chmod 755 /usr/local/cpanel/scripts/{pkgacct,restorepkg}
# File names that old websites and careless uploads leave behind.
printf 'back\\slash\0two\nlines\0\341\361\367\345\337\357.html\0' >/lab/names
thebackup enrol alice /tmp/primary --reseller
thebackup add-copy alice mirror /tmp/mirror
ctl(){ printf '%s' "$2"|su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at line ${BASH_LINENO[0]}";exit 1;fi; }
start(){
 thebackup serve 2>>/lab/server.log &
 pid=$!
 for i in $(seq 100);do if ctl root '{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
trap 'echo "failed at line $LINENO";tail -6 /lab/server.log' ERR
account_status(){ ctl root '{"Action":"status","Account":"alice"}'; }
readfield(){ FIELD=$1 perl -MJSON::PP -0777 -ne 'my $o=decode_json($_);for(split /\./,$ENV{FIELD}){$o=$o->{$_}}print $o//""'; }
waitjob(){
 for i in $(seq 380);do
  status=$(account_status)
  state=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'my $v=decode_json($_);print ($v->{Recovery}?$v->{Recovery}{LastCreation}{State}:$v->{State}{Jobs}[0]{State})')
  if [[ $state = "$1" ]];then
   if [[ $status == *'"Status":"Waiting"'* || $status == *'"Status":"Running"'* ]]; then sleep .1;continue;fi
   return
  fi
  if [[ $state != Queued && $state != Running ]];then echo "got $state expected $1";tail -8 /lab/server.log;exit 1;fi
  sleep .25
 done
 exit 1
}
pause(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
points(){ ctl root "$(printf '{"Action":"accountPoints","Account":"alice","Target":"%s"}' "$1")"; }
proposal(){
 points "$1"|SOURCE="$1" PREV="$(account_status|readfield Recovery.LastCreation.ID)" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{AccountPoints};
 die unless $d->{Skipped}==1 && @{$d->{Points}}==1;
 my $p=$d->{Points}[0];
 print encode_json({Action=>"restoreMissing",Account=>"alice",Confirmation=>"alice",Target=>$ENV{SOURCE},ID=>$p->{ID},Approval=>$p->{Approval},Reviewed=>$ENV{PREV}});'
}
start
format=tar.gz
if [[ "$mode" = incremental ]];then format="";fi
ctl root "$(printf '{"Action":"policy","Account":"alice","Format":"%s","OnDemand":true}' "$format")" >/dev/null
before=$(date +%s%3N)
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
if [[ "$mode" = scale ]];then
 printf 'PASS: full capture with compressed archive, readback and independent replica in %s ms\n' $(( $(date +%s%3N)-before ))
fi
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Files","Scope":{"Parts":["home"]}}}'|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[0]{ID}')
ctl root "$(printf '{"Action":"backup","Account":"alice","PlanID":"%s"}' "$plan")" >/dev/null
waitjob Completed
partial=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
deny points ""
deny ctl root '{"Action":"restoreMissing","Account":"alice","Confirmation":"alice"}'
deny ctl root '{"Action":"holdMissing","Account":"alice","Confirmation":"alice"}'
source /tests/hook-lab.sh
add "Before recovery" record restore before
add "After recovery" record restore after
mv /var/cpanel/users/alice /lab/old-metadata
sed -i 's/^alice:/retired:/' /etc/passwd /etc/group /etc/shadow
hold=$(account_status|perl -MJSON::PP -0777 -ne 'my $approval=decode_json($_)->{HoldApproval};die unless length($approval)==64;print encode_json({Action=>"holdMissing",Account=>"alice",Confirmation=>"alice",Approval=>$approval});')
deny ctl root "$hold"
mv /home/alice /lab/former
touch /var/cpanel/suspended/alice
deny ctl root "$hold"
rm /var/cpanel/suspended/alice
deny ctl partner "$hold"
deny ctl bob "$hold"
deny ctl root "$(printf %s "$hold"|sed 's/"Confirmation":"alice"/"Confirmation":"bob"/')"
# Browser fixture ready
ctl root "$hold" >/dev/null
if [[ "$mode" = scale ]];then
 mv /tmp/primary /tmp/offline
 request=$(proposal mirror)
 before=$(date +%s%3N)
 ctl root "$request" >/dev/null
 waitjob Review
 printf 'PASS: staging from encrypted mirror, verification, adapter and ownership check in %s ms\n' $(( $(date +%s%3N)-before ))
 cd /home/alice/public_html/payload
 sha256sum --quiet -c /lab/files.sha256
 test "$(wc -l </lab/files.sha256)" = 4097
 test -z "$(find . -type f ! -user alice -print -quit)"
 test -z "$(find /var/lib/thebackup -name 'creating-*' -print -quit)"
 grep -qx sibling /home/bob/unchanged
 echo 'PASS: 4,097 matching files including 64 MiB incompressible content, ownership, private staging and sibling isolation'
 exit
fi
if [[ "$mode" = powerloss ]];then
# Replace only the isolated binary copy, leaving the restic mount read-only.
mv /usr/local/thebackup/restic /usr/local/thebackup/restic-real
cat >/usr/local/thebackup/restic <<'WRAPPER'
#!/bin/bash
if [[ $1 == dump && -e /lab/defer ]];then
 touch /lab/staging
 for i in $(seq 200);do if ! test -e /lab/defer;then break;fi;sleep .1;done
 exit 1
fi
exec /restic "$@"
WRAPPER
chmod 755 /usr/local/thebackup/restic
touch /lab/defer
attempt=$(proposal "")
ctl root "$attempt" >/dev/null
for i in $(seq 240);do if test -e /lab/staging;then break;fi;sleep .1;done
test -e /lab/staging
test -n "$(find /var/lib/thebackup -name 'creating-*' -print -quit)"
kill -KILL "$pid"
wait "$pid" || test "$?" = 137
unset pid
rm /lab/defer
start
waitjob Interrupted
test -z "$(find /var/lib/thebackup -name 'creating-*' -print -quit)"
test ! -e /lab/calls
deny ctl root "$attempt"
echo 'PASS: abrupt service loss during package staging retired the private file and interrupted the old job without a cPanel command'
# A crashed process after handing the package to cPanel is a different case.
touch /lab/stall
ctl root "$(proposal "")" >/dev/null
for i in $(seq 260);do if test -f /lab/handoff;then break;fi;sleep .1;done
test -f /lab/handoff
kill -KILL "$pid"
wait "$pid" || test "$?" = 137
unset pid
start
waitjob Interrupted
[[ $status = *'"Unconfirmed":true'* ]]
test -n "$(find /var/lib/thebackup -name 'creating-*' -print -quit)"
test "$(wc -l </lab/calls)" = 1
deny ctl root "$(proposal "" | sed 's/"Reviewed":"[a-f0-9]*"/"Reviewed":""/')"
test "$(wc -l </lab/calls)" = 1
echo 'PASS: abrupt service loss during handoff preserved cPanel staging and required a fresh review with no automatic replay'
exit
fi
deny ctl root "$hold"
deny ctl partner '{"Action":"accountPoints","Account":"alice"}'
deny ctl retired '{"Action":"status","Account":"alice"}'
deny ctl root '{"Action":"backup","Account":"alice"}'
deny points invalid
account_status|grep -q '"Missing":true'
attempt=$(proposal "")
deny ctl bob "$attempt"
deny ctl partner "$attempt"
deny ctl root "$(printf %s "$attempt"|sed 's/"Target":""/"Target":"mirror"/')"
deny ctl root "$(printf %s "$attempt"|sed 's/"Confirmation":"alice"/"Confirmation":"bob"/')"
deny ctl root "$(printf %s "$attempt"|sed "s/\"ID\":\"[a-f0-9]*\"/\"ID\":\"$partial\"/")"
echo 'PASS: typed root-only hold, old identity denied, leftover home and suspension blocked, partial and cross-source requests rejected'
pause true
ctl root "$attempt" >/dev/null
waitjob Queued
deny ctl root "$attempt"
ctl root '{"Action":"queue"}' |grep -q restoreMissing
stop
start
waitjob Interrupted
pause false
deny ctl root "$attempt"
test ! -e /lab/calls
pause true
ctl root "$(proposal "")" >/dev/null
waitjob Queued
cp /lab/old-metadata /var/cpanel/users/alice
pause false
waitjob Failed
rm /var/cpanel/users/alice
test ! -e /lab/calls
echo 'PASS: interrupted creation requires fresh review, account reappearing in the queue stopped before cPanel'
if test -n "$format";then
 touch /lab/skip
 ctl root "$(proposal "")" >/dev/null
 waitjob Partial
 [[ $status = *'"Unconfirmed":true'* ]]
 rm /lab/skip
 test "$(find /var/lib/thebackup -name 'creating-*' |wc -l)" = 1
 revoke=$(proposal "")
 deny ctl root "$(printf %s "$revoke"|sed 's/"Reviewed":"[a-f0-9]*"/"Reviewed":""/')"
 touch /lab/uncertain
 ctl root "$revoke" >/dev/null
 waitjob Partial
 rm /lab/uncertain
 test "$(wc -l </lab/calls)" = 2
 test "$(find /var/lib/thebackup -name 'creating-*' |wc -l)" = 1
 touch /lab/stall
 ctl root "$(proposal "")" >/dev/null
 for i in $(seq 320);do if test -e /lab/handoff;then break;fi;sleep .1;done
 test -e /lab/handoff
 stop
 rm /lab/stall
 start
 waitjob Partial
 [[ $status = *'"Unconfirmed":true'* ]]
 test "$(wc -l </lab/calls)" = 3
 echo 'PASS: transfer errors, false success and interrupted handoff need review, with no automatic retry'
 mv /tmp/primary /tmp/offline
 deny points ""
 sourceLabel=mirror
else
 sourceLabel=""
fi
ctl root '{"Action":"saveCondition","Condition":{"Text":"Review the entire hosting account."}}' >/dev/null
accept(){
 local intent review
 intent=$(proposal "$sourceLabel")
 if review=$(ctl root "$intent" 2>/lab/err);then exit 1;fi
 grep -q '^428 ' /lab/err
 printf %s "$review" |INTENT="$intent" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);my $q=decode_json($ENV{INTENT});die unless @{$d->{Items}};
 $q->{Acceptance}={Ticket=>$d->{Ticket},Accepted=>[map {$_->{ID}}@{$d->{Items}}]};print encode_json($q);'
}
pause true
ctl root "$(accept)" >/dev/null
version=$(ctl root '{"Action":"restoreConditions"}'|readfield Conditions.Revision)
ctl root "$(printf '{"Action":"saveCondition","Approval":"%s","Condition":{"Text":"Check the transfer report."}}' "$version")" >/dev/null
pause false
waitjob Conflict
touch /lab/delay
approved=$(accept)
ctl root "$approved" >/dev/null
for i in $(seq 400);do if test -e /lab/applying;then break;fi;sleep .1;done
test -e /lab/applying
job=$(account_status|readfield Recovery.LastCreation.ID)
deny ctl root "$(printf '{"Action":"cancel","Account":"alice","ID":"%s"}' "$job")"
deny ctl root '{"Action":"activateRecovery","Account":"alice","ID":"alice"}'
rm /lab/delay
waitjob Review
[[ $status != *'private cPanel output'* && $status == *'"IdentityChanged":true'* && $status == *'"Count":2'* ]]
deny ctl root "$approved"
deny ctl alice '{"Action":"status","Account":"alice"}'
deny ctl partner '{"Action":"status","Account":"alice"}'
cmp /lab/former/index.php /home/alice/public_html/index.php
cmp /lab/former/message /home/alice/mail/message
while IFS= read -r -d '' name;do test "$(cat "/home/alice/public_html/$name")" = old;done </lab/names
test "$(readlink /home/alice/public_html/old-link)" = $'\341\361\367'
echo 'PASS: files with unusual names came back'
test "$(stat -c %U /home/alice/public_html/index.php)" = alice
grep -qx sibling /home/bob/unchanged
test -z "$(find /var/lib/thebackup -name 'creating-*' -print -quit)"
if test -n "$format";then
 test "$(tail -1 /lab/calls)" = cpmove-alice.tar.gz
 mv /tmp/offline /tmp/primary
else
 test "$(tail -1 /lab/calls)" = cpmove-alice.tar
fi
for i in $(seq 100);do if grep -q '"Status":"Review"' /var/tmp/receipts/events;then break;fi;sleep .1;done
grep -q '"Status":"Review"' /var/tmp/receipts/events
stop
start
waitjob Review
approval=$(account_status|readfield Recovery.Approval)
test "$(account_status|readfield Recovery.CurrentOwner)" = partner
activation=$(printf '{"Action":"activateRecovery","Account":"alice","ID":"alice","Approval":"%s","Reviewed":"%s","Rebind":true}' "$approval" "$job")
deny ctl root "$(printf %s "$activation"|sed 's/"Reviewed":"[a-f0-9]*"/"Reviewed":""/')"
sed -i 's/OWNER=partner/OWNER=root/' /var/cpanel/users/alice
if ctl root "$activation" >/lab/stale-review 2>/lab/stale-code;then exit 1;fi
grep -q '^409 ' /lab/stale-code
grep -q 'Refresh and check the current WHM owner' /lab/stale-review
sed -i 's/OWNER=root/OWNER=partner/' /var/cpanel/users/alice
ctl root "$activation" >/dev/null
ctl alice '{"Action":"list"}'|grep -q '"Count":2'
deny ctl partner '{"Action":"list"}'
account_status|grep -q '"ExpiryHold":true'
test -n "$(find /var/lib/thebackup -name 'before-*' -print -quit)"
echo 'PASS: verified restricted handoff, before and after hooks, conditions, isolated files, review after restart, explicit activation and expiry hold'
