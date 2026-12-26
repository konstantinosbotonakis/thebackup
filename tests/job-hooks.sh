#!/bin/bash
# Sourced in the networkless hooks lab with two synthetic Linux users.
set -euo pipefail
test -e /.dockerenv && test -e /lab/service.log && test -n "$pid"
runs(){ ctl root '{"Action":"groupRuns"}'; }
latest(){ runs | perl -MJSON::PP -0777 -ne 'print encode_json(decode_json($_)->{GroupRuns}[0])'; }
waitrun(){
 local row
 for n in $(seq 240);do
  row=$(latest)
  if [[ $row == *'"Phase":"Done"'* ]];then
   printf %s "$row"|EXPECTED="$1" perl -MJSON::PP -0777 -ne 'die $_ unless decode_json($_)->{Status} eq $ENV{EXPECTED}'
   return
  fi
  sleep .2
 done
 echo "$row"
 exit 1
}
limits(){ ctl root "$(printf '{"Action":"queueLimits","Limits":{"Paused":%s,"Workers":2,"BackupWorkers":1}}' "$1")" >/dev/null; }
first(){ ctl root '{"Action":"groupJobs"}'|perl -MJSON::PP -0777 -ne 'print encode_json(decode_json($_)->{Groups}[0])'; }
launch(){
 local g approval
 g=$(first)
 approval=$(ctl root "$(printf '{"Action":"previewGroup","Group":%s}' "$g")"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{GroupPreview}{Approval}')
 ctl root "$(printf '{"Action":"runGroup","Group":%s,"Approval":"%s"}' "$g" "$approval")"|perl -MJSON::PP -0777 -ne 'die unless 2==grep {$_->{Queued}} @{decode_json($_)->{Batch}}'
}
events=/var/tmp/receipts/events
ctl root '{"Action":"saveGroup","Group":{"Plan":{"Name":"Team sites","Scope":{"Parts":["home"]}},"Filter":{"Status":"active","All":true}}}' >/dev/null
plan=$(first|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Plan}{ID}')
deny ctl alice '{"Action":"groupRuns"}'
deny ctl partner '{"Action":"groupRuns"}'
deny ctl root "$(makeHook Invalid record backupJob before alice "$plan")"
deny ctl root "$(makeHook Invalid record cloneJob after all "$plan")"
deny ctl root "$(makeHook Invalid record backupJob after all default)"
add "Once before" record backupJob before all "$plan"
add "Once after" record backupJob after all
add "Each account" record backup after all "$plan"
add "Reject" reject backupJob before all
add "Too late" record backupJob before all
launch
waitrun Failed
test ! -f /lab/captures
test "$(wc -l <"$events")" = 2
latest|perl -MJSON::PP -0777 -ne 'my $j=decode_json($_);die unless $j->{Blocked} && $j->{Counts}{Cancelled}==2 && !$j->{Counts}{Attempts} && join(",",map{$_->{Status}}@{$j->{Hooks}}) eq "Completed,Failed,Skipped,Completed"'
tail -1 "$events"|perl -MJSON::PP -ne 'my $e=decode_json($_);die unless $e->{Status} eq "Failed" && $e->{Blocked} && $e->{When} eq "after"'
change removeHook Reject
change removeHook "Too late"
echo 'PASS: root-only whole-job events, scoped rules and failed precondition prevented both captures'

# Retry one of the accounts, without repeating the whole-run events.
add "Broken notification" reject backupJob after all
for u in alice bob;do
 ctl root "$(printf '{"Account":"%s","Action":"queuePolicy","QueuePolicy":{"Retries":1,"DelaySeconds":5}}' "$u")" >/dev/null
done
: >"$events"
touch /lab/fail
limits true
launch
stop
start
test ! -s "$events"
limits false
waitrun Completed
test "$(wc -l <"$events")" = 5
test "$(wc -l </lab/captures)" = 3
PLAN="$plan" perl -MJSON::PP -ne '
 my $e=decode_json($_); die if /site\/|\/tmp|LAB_PRIVATE|root|passwd/;
 die unless $e->{PlanID} eq $ENV{PLAN};
 if ($.==1 || $.==5){
  die if $e->{Account} || $e->{PointID} || $e->{Scheduled} || $e->{Event} ne "backupJob" || $e->{Definition}{Name} ne "Team sites";
  die unless $e->{Counts}{Queued}==2 && $e->{Definition}{Parts}[0] eq "home";
  if ($.==1){$id=$e->{JobID};die if $e->{Finished} || $e->{When} ne "before"}
  else {die unless $id eq $e->{JobID} && $e->{When} eq "after" && $e->{Status} eq "Completed" && $e->{Bytes}>0 && $e->{Files}>=2 && $e->{Finished} && $e->{Counts}{Attempts}==3 && $e->{Counts}{Completed}==2}
 }else{die unless $e->{Event} eq "backup" && $e->{Account} && $e->{GroupRun} eq $id; $seen{$e->{Status}}++}
 END{die unless $seen{Completed}==2 && $seen{Retrying}==1}' "$events"
latest|perl -MJSON::PP -0777 -ne 'my $j=decode_json($_);die unless $j->{Hooks}[-1]{Status} eq "Failed" && $j->{Counts}{Completed}==2'
for u in partner alice;do
 result=$(ctl "$u" '{"Action":"status","Account":"alice"}')
 [[ $result != *GroupRun* && $result != *'Once before'* && $result != *GroupBytes* ]]
done
test "$(stat -c '%u:%a' /var/lib/thebackup/shared-runs)" = 0:600
deny su -s /bin/sh alice -c 'cat /var/lib/thebackup/shared-runs'
change removeHook "Broken notification"
echo 'PASS: durable pause, two encrypted snapshots, three attempts, one post event and a separate notification failure'

# A later registration is never substituted for a pinned precondition.
limits true
launch
add "New requirement" record backupJob before all
limits false
waitrun Failed
test "$(wc -l </lab/captures)" = 3
change removeHook "New requirement"
add "Account guard" reject backup before alice
launch
waitrun Partial
latest|perl -MJSON::PP -0777 -ne 'my $j=decode_json($_);die unless $j->{Counts}{Completed}==1 && $j->{Counts}{Failed}==1'
change removeHook "Account guard"
echo 'PASS: changed preconditions stop admission and mixed account results report a partial backup'

printf '#!/bin/sh\ncat >>/var/tmp/receipts/once\nsleep 30\n' >"$scripts/wait"
chmod 0755 "$scripts/wait"
crash(){
 for i in $(seq 120);do
  if [[ -s /var/tmp/receipts/once ]] && [[ $(wc -l </var/tmp/receipts/once) = "$1" ]];then break;fi
  sleep .1
 done
 test "$(wc -l </var/tmp/receipts/once)" = "$1"
 kill -KILL "$pid"
 wait "$pid" || test "$?" = 137
 unset pid
 start
}
add "Slow before" wait backupJob before all "$plan" 30
before=$(wc -l </lab/captures)
# Midnight must not pass during the test, so use a place where it is about noon.
ZONE=$(printf 'Etc/GMT%+d' $((10#$(date -u +%H)-12)))
export ZONE
first |perl -MJSON::PP -0777 -ne 'my $g=decode_json($_);$g->{Plan}{Times}=[{At=>"00:00",Calendar=>{Zone=>$ENV{ZONE}}}];print encode_json({Action=>"saveGroup",Group=>$g})'|thebackup ctl >/dev/null
crash 1
waitrun Interrupted
test "$(wc -l </lab/captures)" = "$before"
latest|perl -MJSON::PP -0777 -ne 'my $j=decode_json($_);die unless $j->{Scheduled} && $j->{Hooks}[1]{Status} eq "Interrupted" && $j->{Counts}{Cancelled}==2'
change removeHook "Slow before"
add "Slow after" wait backupJob after all "$plan" 30
launch
crash 2
waitrun Completed
latest|perl -MJSON::PP -0777 -ne 'my $j=decode_json($_);die unless !$j->{Scheduled} && $j->{Hooks}[-1]{Status} eq "Interrupted" && $j->{Counts}{Completed}==2'
test "$(wc -l </var/tmp/receipts/once)" = 2
test "$(wc -l </lab/captures)" = "$((before+2))"
runs|perl -MJSON::PP -0777 -ne 'die unless 1==grep {$_->{Scheduled}} @{decode_json($_)->{GroupRuns}}'
if grep -q 'private output omitted' /lab/service.log;then exit 1;fi
echo 'PASS: service loss during scheduled pre-hook and manual post-hook never replays programs or duplicates a scheduled run'
