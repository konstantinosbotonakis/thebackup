#!/bin/bash
# Real Linux users, restic and CGI. Only cPanel ownership and packaging are simulated.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users /var/cpanel/suspended
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner second fresh;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
dest="$3/cpmove-$2/homedir/site"
mkdir -p "$dest" "$dest/../../mysql"
echo "synthetic $2" >"$dest/index.php"
truncate -s 16777216 "$dest/export.bin"
echo "SELECT 12;" >"$dest/../../mysql/${2}_shop.sql"
SCRIPT
cat >/usr/local/thebackup/restic <<'SCRIPT'
#!/bin/bash
if [[ $1 == dump && -e /lab/hold ]];then
 touch /lab/exporting
 while test -e /lab/hold;do sleep .1;done
fi
exec /restic "$@"
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct /usr/local/thebackup/restic
thebackup enrol alice /tmp/alice-store --reseller
thebackup enrol bob /tmp/bob-store
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
start(){
 thebackup serve 2>>/lab/server.log &
 pid=$!
 for i in $(seq 100); do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
trap 'echo "reseller assertion failed at line $LINENO";tail -5 /lab/server.log' ERR
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at line ${BASH_LINENO[0]}";exit 1;fi; }
waitjob(){
 for n in $(seq 240);do
  status=$(ctl root '{"Action":"status","Account":"alice"}')
  current=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]]; then echo "got $current instead of $1";exit 1;fi
  sleep .25
 done
 exit 1
}
pause(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
last(){ printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}'; }
inspect(){ ctl root '{"Action":"resellerPermissions","Account":"alice"}'; }
revision(){ inspect|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Reseller}{Approval}'; }
change(){ printf '{"Action":"saveReseller","Account":"alice","Target":"%s","Approval":"%s","Rules":%s}' "$1" "$(revision)" "$2"; }
save(){ ctl root "$(change "$1" "$2")" >/dev/null; }
revoke(){ ctl root "$(printf '{"Action":"revokeReseller","Account":"alice","Approval":"%s"}' "$(revision)")" >/dev/null; }
defaults(){
 local version
 version=$(ctl root '{"Action":"resellerDefaults"}'|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Reseller}{Revision}')
 ctl root "$(printf '{"Action":"saveResellerDefaults","Approval":"%s","Rules":%s}' "$version" "$1")" >/dev/null
}
start
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
point=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
request(){ printf '{"Account":"alice","Action":"%s","ID":"%s","Path":"%s"}' "$1" "$point" "$2"; }
# Browser fixture ready
streamcheck(){
 local fetch consumer bytes
 ctl partner "$(request download homedir/site/export.bin)" >/dev/null
 waitjob Completed
 fetch=$(printf '{"Action":"fetch","Account":"alice","ID":"%s"}' "$(last)")
 # Pause the consumer after one block so the socket cannot buffer the entire file.
 ctl partner "$fetch" 2>/lab/stream-status | {
  dd bs=4096 count=1 iflag=fullblock status=none
  touch /lab/flowing
  for i in $(seq 200);do if test -e /lab/resume;then break;fi;sleep .1;done
  cat
 } >/lab/partial &
 consumer=$!
 for i in $(seq 200);do if test -e /lab/flowing;then break;fi;sleep .1;done
 test -e /lab/flowing
 test "$(stat -c %s /lab/partial)" = 4096
 revoke
 touch /lab/resume
 if wait "$consumer";then echo 'revoked download did not stop';exit 1;fi
 bytes=$(stat -c %s /lab/partial)
 test "$bytes" -ge 4096
 test "$bytes" -lt 16777216
 grep -q 'download interrupted' /lab/server.log
 grep -q 'unexpected EOF' /lab/stream-status
 save partner '{}'
 deny ctl partner "$fetch"
 echo "PASS: revoked streaming download stopped after $bytes of 16777216 bytes, old download stayed invalid"
}
streamcheck
partner='{"Account":"alice","Action":"status"}'
browse=$(request browse homedir/site)
get=$(request download homedir/site/index.php)
copy=$(request copy homedir/site)
preview=$(request previewFiles homedir/site)
sql=$(request downloadDatabase mysql/alice_shop.sql)
for u in partner alice second;do
 deny ctl "$u" '{"Action":"resellerDefaults"}'
 deny ctl "$u" '{"Action":"resellerPermissions","Account":"alice"}'
 deny ctl "$u" "$(change partner '{}')"
 deny ctl "$u" '{"Action":"saveResellerDefaults","Rules":{"download":"allow"}}'
done
deny ctl partner '{"Action":"status","Account":"bob"}'
deny ctl partner "$preview"
deny ctl partner "$sql"
deny ctl root "$(change second '{}')"
deny ctl root "$(change partner '{"download":"never"}')"
deny ctl root "$(change partner '{"root":"allow"}')"
ctl partner "$browse" |grep -q index.php
ctl partner "$get" >/dev/null
waitjob Completed
fetch=$(printf '{"Action":"fetch","Account":"alice","ID":"%s"}' "$(last)")
ctl partner "$fetch"|grep -qx 'synthetic alice'
deny ctl alice "$fetch"
pause true
ctl partner "$copy" >/dev/null
waitjob Queued
stale=$(change partner '{"download":"allow"}')
defaults '{"download":"never","copy":"deny"}'
deny ctl root "$stale"
waitjob Cancelled
deny ctl root "$(change partner '{"download":"allow"}')"
deny ctl partner "$fetch"
test -z "$(find /var/lib/thebackup -name 'download-*' -print -quit)"
deny ctl partner "$get"
deny ctl partner "$copy"
ctl partner "$browse" >/dev/null
save partner '{"copy":"allow"}'
defaults '{"download":"never","copy":"never"}'
save partner '{"mysqlDownload":"allow"}'
inspect |perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Reseller};
 die unless $d->{Overrides}{copy} eq "allow" && !$d->{Effective}{copy};'
deny ctl partner "$copy"
defaults '{"download":"never","copy":"deny"}'
pause false
ctl partner "$copy" >/dev/null
waitjob Completed
grep -qx 'synthetic alice' /home/alice/TheBackup-*/site/index.php
test "$(stat -c %U /home/alice/TheBackup-*/site/index.php)" = alice
defaults '{}'
deny ctl partner "$fetch"
echo 'PASS: explicit grant, global never, override, stale editor, queued cancellation and expired download after re-grant'
save partner '{"browse":"deny","download":"allow","backup":"allow","mysqlDownload":"allow"}'
deny ctl partner "$get"
deny ctl partner "$browse"
deny ctl partner "$copy"
deny ctl partner "$(printf '{"Action":"downloadArchive","Account":"alice","ID":"%s","Path":"homedir","Format":"tar.gz"}' "$point")"
deny ctl partner "$(request restoreDatabase mysql/alice_shop.sql)"
deny ctl alice "$sql"
ctl partner "$sql" >/dev/null
waitjob Completed
sqlfetch=$(printf '{"Action":"fetch","Account":"alice","ID":"%s"}' "$(last)")
ctl partner "$sqlfetch"|grep -qx 'SELECT 12;'
ctl partner '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
deny ctl partner '{"Action":"backup","Account":"alice"}'
deny ctl alice '{"Action":"backup","Account":"alice"}'
ctl alice "$browse" >/dev/null
stop
start
ctl partner "$sqlfetch"|grep -qx 'SELECT 12;'
test "$(stat -c %U:%a /etc/thebackup/alice.json)" = root:600
test "$(stat -c %U:%a /etc/thebackup/reseller-defaults)" = root:600
if ctl partner "$partner"|grep -Eq '"Grant"|ResellerVersion|ResellerRules|Approval|Overrides|/home/partner';then exit 1;fi
echo 'PASS: restricted home, independent database downloads, on-demand backup, restart and customer isolation'
save partner '{"original":"allow","copy":"deny"}'
deny ctl partner "$sqlfetch"
deny ctl partner "$copy"
ctl partner "$preview" >/dev/null
waitjob Completed
apply=$(printf '{"Action":"applyFiles","Account":"alice","ID":"%s"}' "$(last)")
deny ctl alice "$apply"
revoke
deny ctl partner "$partner"
deny ctl partner '{"Action":"list"}'
save partner '{"original":"allow","copy":"deny"}'
deny ctl partner "$apply"
ctl partner "$preview" >/dev/null
waitjob Completed
ctl partner "$(printf '{"Action":"applyFiles","Account":"alice","ID":"%s"}' "$(last)")" >/dev/null
waitjob Completed
grep -qx 'synthetic alice' /home/alice/site/index.php
undo=$(printf '{"Action":"undoFiles","Account":"alice","ID":"%s"}' "$(last)")
ctl partner "$undo" >/dev/null
waitjob Completed
test ! -e /home/alice/site/index.php
echo 'PASS: revoked previews unusable, actor-bound original file restore and undo verified'
save partner '{}'
touch /lab/hold
ctl partner "$get" >/dev/null
for i in $(seq 200);do if test -e /lab/exporting;then break;fi;sleep .1;done
test -e /lab/exporting
revoke
rm /lab/hold
waitjob Cancelled
save partner '{}'
pause true
ctl partner "$copy" >/dev/null
waitjob Queued
prior=$(change partner '{"mysqlDownload":"allow"}')
sed -i 's/OWNER=partner/OWNER=second/' /var/cpanel/users/alice
deny ctl root "$prior"
deny ctl partner "$partner"
deny ctl second "$partner"
pause false
waitjob Failed
save second '{"download":"deny"}'
deny ctl second "$get"
ctl second "$browse" >/dev/null
deny ctl partner "$browse"
touch /var/cpanel/suspended/second
deny ctl second "$browse"
rm /var/cpanel/suspended/second
sed -i 's/STARTDATE=123/STARTDATE=234/' /var/cpanel/users/second
deny ctl second "$partner"
revoke
deny ctl second "$partner"
echo 'PASS: interrupted export, ownership transfer, suspended and reused reseller, and removal without live access'
enrollment(){
 ctl root '{"Action":"discover"}' | perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);
 my $receipt=$d->{ResellerApprovals}{fresh};
 die unless length($receipt)==64;
 print encode_json({Action=>"enrol",Account=>"fresh",Destination=>"local",Reseller=>JSON::PP::true,ResellerApproval=>$receipt,Approval=>$d->{GroupProfiles}{local}});'
}
old=$(enrollment)
deny ctl root '{"Action":"enrol","Account":"fresh","Destination":"local","Reseller":true}'
sed -i 's/OWNER=partner/OWNER=second/' /var/cpanel/users/fresh
deny ctl root "$old"
old=$(enrollment)
defaults '{"download":"never"}'
deny ctl root "$old"
test ! -e /etc/thebackup/fresh.json
test ! -e /var/lib/thebackup/repositories/fresh
ctl root "$(enrollment)" >/dev/null
deny ctl partner '{"Action":"status","Account":"fresh"}'
ctl second '{"Action":"status","Account":"fresh"}' | perl -MJSON::PP -0777 -ne '
 my $r=decode_json($_)->{Rights};die unless $r->{browse} && !$r->{download};'
echo 'PASS: enrolment binds both owners and the server defaults before creating a repository'
