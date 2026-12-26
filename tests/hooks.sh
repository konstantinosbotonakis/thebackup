#!/bin/bash
# Real Linux account isolation and root-installed programs on a networkless host.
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
source /tests/hook-lab.sh
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
who=${@: -2:1}
dest="${!#}/cpmove-$who/homedir/site"
mkdir -p "$dest"
echo "synthetic $who" >"$dest/index.php"
echo "$who" >>/lab/captures
if test -f /lab/replaced;then sed -i 's/STARTDATE=123/STARTDATE=999/' /var/cpanel/users/alice;fi
if test -f /lab/fail;then rm /lab/fail;exit 1;fi
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct
thebackup enrol alice /tmp/store-alice --reseller
thebackup enrol bob /tmp/store-bob
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
start(){
 LAB_PRIVATE=isolated thebackup serve 2>>/lab/service.log &
 pid=$!
 for i in $(seq 100); do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
trap 'echo "hook assertion failed at line $LINENO"; tail -5 /lab/service.log' ERR
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at line ${BASH_LINENO[0]}";exit 1;fi; }
waitjob(){
 for n in $(seq 260);do
  status=$(ctl root "$(printf '{"Action":"status","Account":"%s"}' "${2:-alice}")")
  current=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'my $j=decode_json($_)->{State}{Jobs}[0];print grep({$_->{Status}=~/^(Running|Waiting)$/} @{$j->{Hooks}})?"Running":$j->{State}')
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running && $current != Retrying ]]; then echo "got $current instead of $1";exit 1;fi
  sleep .2
 done
 exit 1
}
job(){ ctl root "$(printf '{"Account":"alice","Action":"%s"}' "$1")" >/dev/null; }
start
# Browser fixture ready
if [[ "${1:-}" = history-batch ]];then source /tests/history-batch.sh;exit;fi
if [[ "${1:-}" = whole ]];then source /tests/job-hooks.sh;exit;fi
if [[ "${1:-}" = linked ]];then source /tests/linked-jobs.sh;exit;fi
rules='{"Action":"hooks"}'
deny ctl alice "$rules"
deny ctl partner "$rules"
# Program selection is restricted even for the administrator.
ln -s /bin/false "$scripts/alias"
mkfifo "$scripts/pipe"
cp "$scripts/record" "$scripts/writable"
chmod 0777 "$scripts/writable"
cp "$scripts/record" "$scripts/foreign"
chown alice "$scripts/foreign"
cp "$scripts/record" "$scripts/link"
ln "$scripts/link" /lab/second
chmod 4755 "$scripts/reject"
view | perl -MJSON::PP -0777 -ne 'die unless join(",",sort keys %{decode_json($_)->{Hooks}{Programs}}) eq "record,slow"'
chmod 0755 "$scripts/reject"
initial=$(makeHook "Guard" record backup before)
deny ctl alice "$initial"
deny ctl partner "$initial"
ctl root "$initial" >/dev/null
deny ctl root "$initial"
add "Receipt" record backup after
test "$(stat -c '%U:%a' /etc/thebackup/automation-hooks)" = root:600
echo 'PASS: trusted programs only, no links, writable, special, privileged or user-owned files, no reseller access'
events=/var/tmp/receipts/events
ctl root '{"Action":"backup","Account":"bob"}' >/dev/null
waitjob Completed bob
test ! -e "$events"
job backup
waitjob Completed
test "$(wc -l <"$events")" = 2
perl -MJSON::PP -ne '
 die if /homedir|root|tmp|password|credential|script|LAB_PRIVATE/i;
 my $e=decode_json($_);
 die unless $e->{Event} eq "backup" && $e->{Account} eq "alice" && $e->{Attempt}==1;
 if ($.==1){die unless $e->{When} eq "before" && $e->{Status} eq "Running" && !$e->{Finished}}
 if ($.==2){die unless $e->{When} eq "after" && $e->{Status} eq "Completed" && $e->{Finished} && $e->{Files}==1 && length($e->{PointID})==64}
' "$events"
for actor in alice partner;do
 result=$(ctl "$actor" '{"Action":"status","Account":"alice"}')
 [[ $result != *Hooks* && $result != *Receipt* && $result != *Guard* ]]
done
if grep -q 'private output omitted' /lab/service.log;then exit 1;fi
point=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
before=$(wc -l </lab/captures)
stop;start
add "Check guard" reject backup before
job backup
waitjob Failed
test "$(wc -l </lab/captures)" = "$before"
tail -1 "$events" |perl -MJSON::PP -0777 -ne 'my $e=decode_json($_);die unless $e->{Blocked} && $e->{When} eq "after" && $e->{Status} eq "Failed"'
change disableHook "Check guard"
add "Slow guard" slow backup before alice "" 1
job backup
waitjob Failed
[[ $status = *'Timed out'* ]]
test "$(wc -l </lab/captures)" = "$before"
change removeHook "Slow guard"
echo 'PASS: isolated UID, sparse JSON, before and after ordering, failure and timeout stop packaging'
printf '\n# new version\n' >>"$scripts/record"
job backup
waitjob Failed
[[ $status = *'"Status":"Changed"'* ]]
test "$(wc -l </lab/captures)" = "$before"
change removeHook "Guard"
change removeHook "Receipt"
add "This plan" record backup before alice default
plan=$(ctl root '{"Account":"alice","Action":"savePlan","Plan":{"Name":"Website","Scope":{"Parts":["home"]}}}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[0]{ID}')
add "Named backup" record backup after alice "$plan"
: >"$events"
ctl root "$(printf '{"Account":"alice","Action":"backup","PlanID":"%s"}' "$plan")" >/dev/null
waitjob Completed
test "$(wc -l <"$events")" = 1
grep -q "$plan" "$events"
ctl root '{"Account":"alice","Action":"queuePolicy","QueuePolicy":{"Retries":1,"DelaySeconds":5}}' >/dev/null
add "Attempt result" record backup after alice default
: >"$events"
touch /lab/fail
job backup
waitjob Completed
test "$(wc -l <"$events")" = 4
perl -MJSON::PP -ne 'my $e=decode_json($_); die unless $e->{Attempt}==int(($.+1)/2); die if $.==2 && $e->{Status} ne "Retrying"; die if $.==4 && $e->{Status} ne "Completed"' "$events"
view | perl -MJSON::PP -0777 -ne 'my $v=decode_json($_)->{Hooks};my ($h)=grep {$_->{Name} eq "Attempt result"} @{$v->{Items}};die unless $v->{Latest}{$h->{ID}}{Result}{Attempt}==2'
echo 'PASS: program drift blocked execution, plan-specific hooks and two real capture attempts verified'
# A backup that cannot start, here without locked storage: nothing to prepare,
# but still a result.
locked=$(ctl root '{"Account":"alice","Action":"savePlan","Plan":{"Name":"Locked","LockDays":9,"Retention":{"Last":2,"Daily":7},"Scope":{"Parts":["home"]}}}' | perl -MJSON::PP -0777 -ne 'print((grep {$_->{Name} eq "Locked"} @{decode_json($_)->{State}{Plans}})[0]{ID})')
add "Prepare" record backup before alice "$locked"
add "Tell me" record backup after alice "$locked"
: >"$events"
count=$(wc -l </lab/captures)
ctl root '{"Account":"alice","Action":"queuePolicy","QueuePolicy":{}}' >/dev/null
ctl root "$(printf '{"Account":"alice","Action":"backup","PlanID":"%s"}' "$locked")" >/dev/null
waitjob Failed
test "$(wc -l </lab/captures)" = "$count"
test "$(wc -l <"$events")" = 1
perl -MJSON::PP -ne 'my $e=decode_json($_);die unless $e->{When} eq "after" && $e->{Status} eq "Failed" && !$e->{Blocked}' "$events"
[[ $status = *'"Status":"Skipped"'* ]]
change removeHook "Prepare"
change removeHook "Tell me"
echo 'PASS: a backup that cannot start reaches the programs after it'
add "Export" record download before
add "Failed export notification" reject download after
add "Recover" record restore after
add "Refresh catalogue" record index after
: >"$events"
request(){ printf '{"Account":"alice","Action":"%s","ID":"%s","Path":"homedir/site/index.php"}' "$1" "$point"; }
ctl alice "$(request download)" >/dev/null
waitjob Completed
id=$(printf %s "$status" |perl -MJSON::PP -0777 -ne 'my $j=decode_json($_)->{State}{Jobs}[0];die unless $j->{Hooks}[1]{Status} eq "Failed";print $j->{ID}')
ctl alice "$(printf '{"Action":"fetch","Account":"alice","ID":"%s"}' "$id")"|grep -qx 'synthetic alice'
ctl partner "$(request copy)" >/dev/null
waitjob Completed
grep -qx 'synthetic alice' /home/alice/TheBackup-*/index.php
job index
waitjob Completed
test "$(wc -l <"$events")" = 3
perl -MJSON::PP -ne 'my $e=decode_json($_);die unless $e->{Event} eq (qw(download restore index))[$.-1];die if /index.php|homedir|site|tmp/' "$events"
echo 'PASS: verified restore, download still fetchable after post failure, refresh hook and no file names in events'
add "Blocking script" slow check before alice "" 30
job check
for n in $(seq 80);do
 result=$(ctl root '{"Action":"status","Account":"alice"}')
 if printf %s "$result" |perl -MJSON::PP -0777 -ne 'my $j=decode_json($_)->{State}{Jobs}[0];exit(($j->{Hooks}[0]{Status}//"") eq "Running"?0:1)';then break;fi
 sleep .1
done
id=$(printf %s "$result" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}')
ctl root "$(printf '{"Action":"cancel","Account":"alice","ID":"%s"}' "$id")" >/dev/null
waitjob Cancelled
change removeHook "Blocking script"
echo 'PASS: a running hook was cancelled with its operation'

# Every matching tenant gets its own event for a shared run.
ctl root '{"Action":"saveGroup","Group":{"Plan":{"Name":"Team sites","Scope":{"Parts":["home"]}},"Filter":{"Status":"active","All":true}}}' >/dev/null
group=$(ctl root '{"Action":"groupJobs"}'|perl -MJSON::PP -0777 -ne 'print encode_json(decode_json($_)->{Groups}[0])')
groupid=$(printf %s "$group"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Plan}{ID}')
add "Team hook" record backup after all "$groupid"
: >"$events"
approval=$(ctl root "$(printf '{"Action":"previewGroup","Group":%s}' "$group")"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{GroupPreview}{Approval}')
ctl root "$(printf '{"Action":"runGroup","Group":%s,"Approval":"%s"}' "$group" "$approval")" >/dev/null
waitjob Completed alice
waitjob Completed bob
test "$(wc -l <"$events")" = 2
PLAN="$groupid" perl -MJSON::PP -ne 'my $e=decode_json($_);die unless $e->{PlanID} eq $ENV{PLAN};$seen{$e->{Account}}++;END {die unless $seen{alice}==1 && $seen{bob}==1}' "$events"
echo 'PASS: separate hook results for both accounts in one shared job'
touch /lab/replaced
: >"$events"
job backup
waitjob Failed
test "$(wc -l <"$events")" = 1
grep -q '"When":"before"' "$events"
[[ $status = *'"Status":"Account changed"'* ]]
echo 'PASS: identity change during packaging suppressed the after-hook'
add "Protect the account" record check before
job check
waitjob Failed
test "$(wc -l <"$events")" = 1
echo 'PASS: replaced account cannot trigger a hook bound to its predecessor'
