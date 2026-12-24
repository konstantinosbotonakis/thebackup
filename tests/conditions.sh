#!/bin/bash
# Real Unix peers, queue and restic. No live accounts or network access.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
dest="$3/cpmove-$2/homedir/site"
mkdir -p "$dest"
echo "synthetic $2" >"$dest/index.php"
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct
thebackup enrol alice /tmp/alice-store --reseller
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
start(){
 thebackup serve &
 pid=$!
 for i in $(seq 100); do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
trap 'echo "condition assertion failed at line $LINENO"' ERR
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at line ${BASH_LINENO[0]}";exit 1;fi; }
waitjob(){
 for n in $(seq 180);do
  status=$(ctl root '{"Action":"status","Account":"alice"}')
  current=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]]; then echo "got $current instead of $1";exit 1;fi
  sleep .25
 done
 exit 1
}
start
ctl root '{"Action":"policy","Account":"alice","OriginalRestore":true}' >/dev/null
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
point=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
copy=$(printf '{"Action":"copy","Account":"alice","ID":"%s","Path":"homedir/site"}' "$point")
# Browser fixture ready
source /tests/privacy-lab.sh
list='{"Action":"restoreConditions"}'
policy(){ ctl root "$list"; }
revision(){ policy |perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Conditions}{Revision}'; }
pause(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
edit(){
 ctl root "$(printf '{"Action":"saveCondition","Approval":"%s","Condition":{"ID":"%s","Text":"%s","Disabled":%s}}' "$(revision)" "$1" "$2" "$3")" >/dev/null
}
review(){
 local result
 if result=$(ctl "$1" "$2" 2>/lab/err);then echo 'restore unexpectedly accepted' >&2;exit 1;fi
 grep -q '^428 ' /lab/err
 printf %s "$result" |REQUEST="$2" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);
 die if /Hidden draft/;
 die unless @{$d->{Items}}==2 && length($d->{Ticket})==64;
 my $request=decode_json($ENV{REQUEST});
 $request->{Acceptance}={Ticket=>$d->{Ticket},Accepted=>[map {$_->{ID}} @{$d->{Items}}]};
 print encode_json($request);'
}
pause true
ctl alice "$copy" >/dev/null
draft='{"Action":"saveCondition","Condition":{"Text":"Hidden draft","Disabled":true}}'
for actor in alice partner;do
 deny ctl "$actor" "$list"
 deny ctl "$actor" "$draft"
 deny ctl "$actor" '{"Action":"removeCondition"}'
done
ctl root "$draft" >/dev/null
deny ctl root "$draft"
edit "" "Confirm the destination." false
edit "" "Check the restore date." false
test "$(stat -c '%U:%a' /etc/thebackup/restore-conditions)" = root:600
pause false
waitjob Conflict
[[ $status = *'Restore conditions changed'* ]]
test -z "$(find /home/alice -name 'TheBackup-*' -print -quit)"
echo 'PASS: root-only global configuration, stale editor rejection and pre-policy queued restore stopped'
# Test the panel CGI and HTTP challenge as the actual account UID.
printf %s "$copy"|su -s /bin/sh alice -c "REMOTE_USER=alice REQUEST_METHOD=POST SERVER_PROTOCOL=HTTP/1.1 HTTP_HOST=lab.example HTTPS=on HTTP_ORIGIN=https://lab.example HTTP_X_THEBACKUP=1 CONTENT_LENGTH=${#copy} CONTENT_TYPE=application/json /usr/local/thebackup/thebackup panel" >/lab/panel
grep -qi '^Status: 428' /lab/panel
grep -q 'Confirm the destination' /lab/panel
if grep -q 'Hidden draft' /lab/panel;then exit 1;fi
deny ctl bob "$copy"
approved=$(review partner "$copy")
deny ctl alice "$approved"
deny ctl root "$approved"
deny ctl partner "$(printf %s "$approved"|sed 's|homedir/site|homedir/site/index.php|')"
pause true
ctl partner "$approved" >/dev/null
stop
start
pause false
waitjob Completed
grep -q 'synthetic alice' /home/alice/TheBackup-*/site/index.php
test "$(stat -c %U /home/alice/TheBackup-*/site/index.php)" = alice
[[ $status = *'"Role":"Reseller"'* && $status != *'Confirm the destination'* && $status != *Ticket* ]]
foreign=$(ctl alice '{"Action":"status","Account":"alice"}')
[[ $foreign != *'"Conditions":'* && $foreign != *'Hidden draft'* ]]
deny ctl partner "$approved"
echo 'PASS: CGI review, actor and destination binding, accepted reseller restore after restart and private receipt'
approved=$(review alice "$copy")
stop
start
deny ctl alice "$approved"
approved=$(review root "$copy")
pause true
ctl root "$approved" >/dev/null
first=$(policy|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Conditions}{Items}[1]{ID}')
edit "$first" "Updated destination check." false
pause false
waitjob Conflict
test "$(find /home/alice -type d -name 'TheBackup-*'|wc -l)" = 1
approved=$(review alice "$copy")
edit "$first" "Updated destination check." true
deny ctl alice "$approved"
ctl root "$(printf '{"Action":"removeCondition","Approval":"%s","Condition":{"ID":"%s"}}' "$(revision)" "$first")" >/dev/null
echo 'PASS: stale sessions, updated terms and disabled clauses cannot reuse prior reviews'
ctl alice "$(printf '{"Account":"alice","Action":"download","ID":"%s","Path":"homedir/site/index.php"}' "$point")" >/dev/null
waitjob Completed
ctl alice "$(printf '{"Account":"alice","Action":"previewFiles","ID":"%s","Path":"homedir/site"}' "$point")" >/dev/null
waitjob Completed
preview=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}')
apply=$(printf '{"Account":"alice","Action":"applyFiles","ID":"%s"}' "$preview")
deny ctl alice "$apply"
edit "" "Review existing files." false
ctl alice "$(review alice "$apply")" >/dev/null
waitjob Completed
grep -q 'synthetic alice' /home/alice/site/index.php
restore=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}')
undo=$(printf '{"Account":"alice","Action":"undoFiles","ID":"%s"}' "$restore")
deny ctl alice "$undo"
ctl alice "$(review alice "$undo")" >/dev/null
waitjob Completed
test ! -e /home/alice/site/index.php
echo 'PASS: download and preview unchanged, separate accepted in-place restore and undo'
stop
chmod 0644 /etc/thebackup/privacy-notices
if timeout 5 thebackup serve >/lab/out 2>&1;then exit 1;fi
grep -q "invalid or unreadable privacy notices" /lab/out
chmod 0600 /etc/thebackup/privacy-notices
chmod 0644 /etc/thebackup/restore-conditions
if timeout 5 thebackup serve >/lab/out 2>&1;then exit 1;fi
grep -q "invalid or unreadable restore conditions" /lab/out
chmod 0600 /etc/thebackup/restore-conditions
printf '{}\n' >/etc/thebackup/restore-conditions
if timeout 5 thebackup serve >/lab/out 2>&1;then exit 1;fi
grep -q 'invalid or unreadable restore conditions' /lab/out
echo 'PASS: insecure or malformed policy stops startup'
