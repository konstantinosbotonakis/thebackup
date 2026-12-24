#!/bin/bash
# Called only from the isolated monitor fixture. Backdate synthetic receipts
# with the daemon stopped. Never change the system clock or repository data.
set -Eeuo pipefail
test -e /.dockerenv && test -e /lab/log && test -n "$pid"
trap 'echo "Activity assertion failed at $LINENO";tail -6 /lab/log' ERR
config='{"Action":"activityRetention"}'
history='{"Action":"recentJobs"}'
status(){ ctl root '{"Action":"status","Account":"alice"}'; }
preview(){
 ctl root "$config"|DAYS="$1" ALERTS="$2" HOURS="$3" PAUSE="${4:-0}" perl -MJSON::PP -0777 -ne '
 my $p=decode_json($_)->{Activity}{Policy};
 @$p{qw(LogDays AlertDays QueueHours Paused)}=(int($ENV{DAYS}),int($ENV{ALERTS}),int($ENV{HOURS}),$ENV{PAUSE}?JSON::PP::true:JSON::PP::false);
 print encode_json({Action=>"previewActivityRetention",Activity=>$p})'
}
save(){
 ctl root "$1"|perl -MJSON::PP -0777 -ne 'my $a=decode_json($_)->{Activity};print encode_json({Action=>"saveActivityRetention",Activity=>$a->{Policy},Approval=>$a->{Approval}})'
}
hash(){ (cd /tmp;find store-alice store-bob -type f ! -path '*/locks/*' -print0|sort -z|xargs -0 sha256sum)|sha256sum; }
ctl root '{"Action":"saveGroup","Group":{"Plan":{"Name":"Team sites","Scope":{"Parts":["home"]},"Monitor":{"GapMinutes":2880}},"Filter":{"Status":"active","All":true}}}' >/dev/null
g=$(ctl root '{"Action":"groupJobs"}'|perl -MJSON::PP -0777 -ne 'print encode_json(decode_json($_)->{Groups}[0])')
approval=$(ctl root "$(printf '{"Action":"previewGroup","Group":%s}' "$g")"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{GroupPreview}{Approval}')
ctl root "$(printf '{"Action":"runGroup","Group":%s,"Approval":"%s"}' "$g" "$approval")" >/dev/null
settle
for i in $(seq 100);do
 if ctl root '{"Action":"groupRuns"}' |grep -q '"Phase":"Done"';then break;fi
 sleep .1
done
point=$(status|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
test "${#point}" = 64
pin=$(printf '{"Action":"annotate","Account":"alice","ID":"%s","PinDays":5,"Annotation":{"Pinned":true,"Note":"private mark"}}' "$point")
deny ctl alice "$pin"
deny ctl partner "$pin"
ctl root "$pin" >/dev/null
deny ctl root "$pin"
status|perl -MJSON::PP -MTime::Piece -0777 -ne 'my ($a)=values %{decode_json($_)->{State}{Notes}}; $a->{Until}=~s/\.\d+Z$/Z/;my $dt=Time::Piece->strptime($a->{Until},"%Y-%m-%dT%H:%M:%SZ")->epoch-time;die unless $dt>431880 && $dt<=432002'
for u in partner alice;do
 deny ctl "$u" "$config"
 deny ctl "$u" "$history"
 deny ctl "$u" '{"Action":"previewActivityRetention","Activity":{"LogDays":1}}'
 if ctl "$u" '{"Action":"status","Account":"alice"}'|grep -Eq 'private mark|"Until"|Team sites';then exit 1;fi
done
echo 'PASS: timed pin bound to server clock, blind overwrite rejected, retention restricted to administrators'
stop
state=$(find /var/lib/thebackup -name state.json|xargs grep -l 'private mark')
test -f "$state"
fixture(){
 FILE="$1" MODE="$2" perl -MJSON::PP -MPOSIX=strftime -e '
 my ($file,$mode)=@ENV{qw(FILE MODE)};
 my $date=sub {strftime("%Y-%m-%dT%H:%M:%SZ",gmtime(time-$_[0]*3600))};
 my $old=$date->(240);
 my $d;
 if(-e $file){open my $f,"<",$file or die;local $/;$d=decode_json(<$f>);close $f}
 if($mode eq "jobs"){
  my $first=$d->{Jobs}[0];$first->{Started}=$first->{Finished}=$first->{Created}=$old;
  my @jobs;
  for my $i(1..5){
   my $j={ID=>sprintf("%064x",$i),Action=>"check",State=>"Completed",Created=>$old,Started=>$old,Finished=>$old};
   if($i==1){$j->{Action}="applyFiles"}
   if($i==2){$j->{State}="Partial";$j->{Unconfirmed}=JSON::PP::true}
   if($i==3){$j->{State}="Queued";$j->{Paused}=JSON::PP::true;delete $j->{Finished}}
   if($i==4){$j->{State}="Failed";$j->{Finished}=$date->(18);$j->{Problem}="private problem";$j->{Path}="private file"}
   if($i==5){$j->{Finished}=$date->(1)}
   push @jobs,$j;
  }
  unshift @{$d->{Jobs}},@jobs
 }elsif($mode eq "runs"){
  die unless $d->[0]{Phase} eq "Done";$d->[0]{Finished}=$old;$d->[0]{Created}=$old;$d->[0]{Started}=$old
 }elsif($mode eq "report"){
  $d->[0]{Report}{Time}=$old;
 }elsif($mode eq "alerts"){
  $d={Recent=>[{Account=>"alice",Name=>"Closed yesterday",Since=>$old,Closed=>$date->(25)},{Account=>"bob",Name=>"Older alert",Since=>$old,Closed=>$old}]}
 }elsif($mode eq "again"){
  for my $j(@{$d->{Jobs}}){if($j->{State} eq "Failed"){$j->{Finished}=$old}}
 }else{die}
 umask 0077;
 open my $out,">",$file or die;print $out encode_json($d);close $out or die;'
}
fixture "$state" jobs
fixture /var/lib/thebackup/shared-runs runs
fixture /etc/thebackup/account-groups report
fixture /var/lib/thebackup/monitor-state alerts
start
before=$(hash)
# Activity browser fixture ready
ctl root "$config"|perl -MJSON::PP -0777 -ne 'my $v=decode_json($_)->{Activity};die if $v->{Policy}{LogDays} || $v->{Policy}{AlertDays} || $v->{Policy}{QueueHours}!=48 || $v->{Counts}{Jobs}'
ctl root "$history"|perl -MJSON::PP -0777 -ne 'my $p=decode_json($_)->{RecentJobs};die unless $p->{Total}==3;die if /private problem|private file|private mark/'
ctl root '{"Action":"recentJobs","Search":"alice","Target":"attention"}'|perl -MJSON::PP -0777 -ne 'my $p=decode_json($_)->{RecentJobs};die unless $p->{Total}==1 && $p->{Rows}[0]{State} eq "Failed"'
req=$(preview 7 3 12)
ctl root "$req"|perl -MJSON::PP -0777 -ne '
 my $c=decode_json($_)->{Activity}{Counts}; die $_ unless $c->{Accounts}==1 && $c->{Jobs}==1 && $c->{Alerts}==1 && $c->{Runs}==1 && $c->{Reports}==1 && $c->{Protected}==2'
apply=$(save "$req")
deny ctl partner "$apply"
deny ctl alice "$apply"
denied=$(printf %s "$apply" |perl -MJSON::PP -0777 -ne 'my $d=decode_json($_);$d->{Activity}{LogDays}=1;print encode_json($d)')
deny ctl root "$denied"
test "$(hash)" = "$before"
ctl root "$(save "$(preview 7 3 12 1)")" >/dev/null
deny ctl root "$apply"
stop;start
status|perl -MJSON::PP -0777 -ne 'die unless @{decode_json($_)->{State}{Jobs}}==6'
echo 'PASS: dry run reports exact records, changed settings and stale confirmation refused, pause survives restart'
apply=$(save "$(preview 7 3 12)")
ctl root "$apply" |perl -MJSON::PP -0777 -ne '
 my $c=decode_json($_)->{Activity}{Counts};die $_ unless $c->{Jobs}==1 && $c->{Alerts}==1 && $c->{Runs}==1 && $c->{Reports}==1 && !$c->{Failed}'
deny ctl root "$apply"
ctl root "$history"|perl -MJSON::PP -0777 -ne 'die unless decode_json($_)->{RecentJobs}{Total}==2'
status|perl -MJSON::PP -0777 -ne '
 my $s=decode_json($_)->{State};die unless @{$s->{Jobs}}==5 && @{$s->{Points}}==1 && grep {$_->{Pinned} && $_->{Until}} values %{$s->{Notes}}'
ctl root '{"Action":"queue"}' | grep -q '"Paused":true'
if ctl root '{"Action":"groupJobs"}' | grep -q '"Report"';then exit 1;fi
if ctl root '{"Action":"groupRuns"}' | grep -q '"GroupRuns"';then exit 1;fi
view | perl -MJSON::PP -0777 -ne '
 my $m=decode_json($_)->{Monitoring};
 die unless @{$m->{Rows}}==2 && @{$m->{Recent}}==1 && $m->{Recent}[0]{Account} eq "alice"'
test "$(hash)" = "$before"
echo 'PASS: shared summary, finished activity and cleared alert expired while active monitor membership, undo window and encrypted repositories survived'
stop
fixture "$state" again
start
for i in $(seq 80);do
 if status|perl -MJSON::PP -0777 -ne 'exit(@{decode_json($_)->{State}{Jobs}}==4 ? 0:1)';then break;fi;sleep .1
done
status|perl -MJSON::PP -0777 -ne 'die unless @{decode_json($_)->{State}{Jobs}}==4'
test "$(hash)" = "$before"
ctl alice "$(printf '{"Action":"copy","Account":"alice","Enqueue":true,"ID":"%s","Path":"homedir/site/index.php"}' "$point")" >/dev/null
for i in $(seq 180);do
 if find /home/alice -name index.php |grep -q .;then break;fi;sleep .2
done
grep -qx 'synthetic alice' /home/alice/TheBackup-*/index.php
echo 'PASS: unattended cleanup after restart and customer file recovery from the retained point'
stop
echo '{"Revision":"bad","LogDays":-1}' >/etc/thebackup/activity-retention
start
deny ctl root "$config"
test "$(ctl root "$history"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{RecentJobs}{Hours}')" = 48
status|perl -MJSON::PP -0777 -ne 'my $s=decode_json($_)->{State};die unless @{$s->{Points}}==1 && @{$s->{Jobs}}>=4'
echo 'PASS: unreadable retention policy stopped age-based cleanup without disabling account access'
