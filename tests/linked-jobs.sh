#!/bin/bash
# Called only from the isolated hooks lab.
set -euo pipefail
test -e /.dockerenv && test -e /lab/service.log && test -n "$pid"
runs(){ ctl root '{"Action":"groupRuns"}'; }
group(){
 ctl root '{"Action":"groupJobs"}'|NAME="$1" perl -MJSON::PP -0777 -ne '
 my ($g)=grep {$_->{Plan}{Name} eq $ENV{NAME}} @{decode_json($_)->{Groups}};die unless $g;print encode_json($g)'
}
planid(){ group "$1"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Plan}{ID}'; }
create(){
 local after=""
 if [[ -n ${2:-} ]];then after=$(printf ',"After":{"PlanID":"%s","Minutes":%s}' "$2" "$3");fi
 ctl root "$(printf '{"Action":"saveGroup","Group":{"Plan":{"Name":"%s","Scope":{"Parts":["home"]}},"Filter":{"Status":"active","Rows":[[{"Field":"account","Values":["alice"]}]]}%s}}' "$1" "$after")" >/dev/null
}
# Midnight must not pass during the test, so use a place where it is about noon.
ZONE=$(printf 'Etc/GMT%+d' $((10#$(date -u +%H)-12)))
export ZONE
enableclock(){
 group "$1"|perl -MJSON::PP -0777 -ne 'my $g=decode_json($_);$g->{Plan}{Times}=[{At=>"00:00",Calendar=>{Zone=>$ENV{ZONE}}}];print encode_json({Action=>"saveGroup",Group=>$g})'|thebackup ctl >/dev/null
}
settled(){
 for i in $(seq 280);do
  if runs|N="$1" perl -MJSON::PP -0777 -ne '
  my $r=decode_json($_)->{GroupRuns}||[];
  exit(@$r==$ENV{N} && !(grep {$_->{Phase} ne "Done"} @$r)?0:1)';then return;fi
  sleep .5
 done
 runs
 exit 1
}
create Nightly
p=$(planid Nightly)
create Immediate "$p" 0
create Delayed "$p" 1
create Paused "$p" 30
create Chain "$(planid Immediate)" 0
deny ctl root "$(printf '{"Action":"removeGroup","Group":%s}' "$(group Nightly)")"
deny ctl root "$(group Nightly|P="$(planid Chain)" perl -MJSON::PP -0777 -ne 'my $g=decode_json($_);$g->{After}={PlanID=>$ENV{P},Minutes=>0};print encode_json({Action=>"saveGroup",Group=>$g})')"
deny create Negative "$p" -1
g=$(group Nightly)
approval=$(ctl root "$(printf '{"Action":"previewGroup","Group":%s}' "$g")"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{GroupPreview}{Approval}')
ctl root "$(printf '{"Action":"runGroup","Group":%s,"Approval":"%s"}' "$g" "$approval")" >/dev/null
settled 1
runs|perl -MJSON::PP -0777 -ne 'my $r=decode_json($_)->{GroupRuns}[0];die if $r->{Next} || $r->{Scheduled} || $r->{Status} ne "Completed"'
echo 'PASS: manual backup did not start linked jobs, circular and negative schedules and deleting a predecessor refused'
enableclock Nightly
settled 4
group Paused|perl -MJSON::PP -0777 -ne 'my $g=decode_json($_);$g->{Plan}{Disabled}=JSON::PP::true;print encode_json({Action=>"saveGroup",Group=>$g})' |thebackup ctl >/dev/null
runs|perl -MJSON::PP -0777 -ne '
 my ($last,$middle,$first)=@{decode_json($_)->{GroupRuns}};
 die unless $last->{Definition}{Name} eq "Chain" && $last->{ParentRun} eq $middle->{ID} && $middle->{ParentRun} eq $first->{ID} && $first->{Next}[0]{RunID} eq $middle->{ID} && $first->{Next}[1]{Status} eq "Scheduled"'
test "$(wc -l </lab/captures)" = 4
stop
start
echo 'PASS: two immediate links committed in order and one delayed start pending across restart'
create Gate
gate=$(planid Gate)
create Suppressed "$gate" 0
add Notify reject backupJob after all "$gate"
enableclock Gate
settled 5
runs|perl -MJSON::PP -0777 -ne '
 my ($gate)=grep {$_->{Definition}{Name} eq "Gate"} @{decode_json($_)->{GroupRuns}};
 die unless $gate->{Status} eq "Completed" && $gate->{Next}[0]{Status} eq "Skipped"'
echo 'PASS: failed notification kept the verified backup but suppressed the following job'
settled 6
stop
start
runs|perl -MJSON::PP -0777 -ne '
 my $runs=decode_json($_)->{GroupRuns};
 my ($parent)=grep {$_->{Scheduled} && $_->{Definition}{Name} eq "Nightly"} @$runs;
 my ($delayed)=grep {$_->{Definition}{Name} eq "Delayed"} @$runs;
 die unless @$runs==6 && $parent->{Next}[2]{Status} eq "Changed" && $parent->{Next}[1]{RunID} eq $delayed->{ID} && $delayed->{ParentRun} eq $parent->{ID} && $delayed->{Status} eq "Completed"'
test "$(wc -l </lab/captures)" = 6
echo 'PASS: delayed trigger survived restart, ran once and did not release a paused sibling'
waitlog(){
 for i in $(seq 300);do if grep -q "$1" /lab/service.log;then return;fi;sleep .1;done
 echo "nothing in the log about $1"
 exit 1
}
clock(){
 group "$1"|AT="$2" perl -MJSON::PP -0777 -ne 'my $g=decode_json($_);$g->{Plan}{Times}=[{At=>$ENV{AT}}];print encode_json({Action=>"saveGroup",Group=>$g})'|thebackup ctl >/dev/null
}
# Yesterday evening somebody else held the settings of the server, and then the
# service stopped.
create Evening
clock Evening 23:59
stop
touch -d "$(date -d "@$(($(date +%s)-86400))" +%Y-%m-%d) 23:00" /var/lib/thebackup/schedules-seen
perl -MFcntl=:flock -e 'open my $f,">>",shift or die;flock $f,LOCK_EX or die;sleep 600' /var/lib/thebackup/enrol.lock &
holder=$!
sleep .5
start
waitlog "group schedule $(planid Evening): "
sleep 1
stop
kill "$holder"
wait "$holder"||:
start
settled 7
echo 'PASS: a shared run that could not start is still owed after a restart'
# Without a saved record of the run nothing may start. It starts once there is
# space for the record again.
mv /var/lib/thebackup/shared-runs /lab/runs
mkdir /var/lib/thebackup/shared-runs
create Unrecorded
clock Unrecorded 00:00
waitlog "group schedule $(planid Unrecorded): "
rmdir /var/lib/thebackup/shared-runs
mv /lab/runs /var/lib/thebackup/shared-runs
create Nudge
settled 8
echo 'PASS: a shared run that could not be recorded starts later'
