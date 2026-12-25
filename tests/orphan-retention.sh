#!/bin/bash
# Called only by the synthetic history fixture. Only the timestamps of new
# test snapshots are backdated. The operating system clock is unchanged.
set -Eeuo pipefail
test -e /.dockerenv && test -x /restic && test -d /lab
trap 'echo "orphan test failed at $LINENO";tail -5 /lab/server.log' ERR
cat >/usr/local/thebackup/restic <<'WRAP'
#!/bin/bash
set -eu
if [[ $1 = backup && -e /lab/date ]];then
 shift
 exec /restic backup --time "$(cat /lab/date)" "$@"
fi
if [[ $1 = check && -e /lab/stop ]];then
 touch /lab/checking
 for i in $(seq 600);do if [[ ! -e /lab/stop ]];then exec /restic "$@";fi;sleep .1;done
 exit 1
fi
if [[ $1 = forget && $RESTIC_REPOSITORY = /storage/first && -e /lab/defer-primary ]];then exit 1;fi
if [[ $1 = forget ]];then
 ids=("${@:2}")
 while [[ "${ids[0]}" = -o ]];do
  case ${ids[1]} in
   sftp.connections=2) touch /lab/sftp-option;;
   'sftp.args=-oServerAliveInterval=20 -oServerAliveCountMax=3') ;;
   *) exit 1;;
  esac
  ids=("${ids[@]:2}")
 done
 test "${#ids[@]}" -gt 0
 for id in "${ids[@]}";do [[ $id =~ ^[0-9a-f]{64}$ ]];done
 echo "${#ids[@]}" >>/lab/forgot
fi
exec /restic "$@"
WRAP
chmod 755 /usr/local/thebackup/restic
echo '{"cold":"/storage/accounts"}' >/etc/thebackup/destinations
record 101 first
thebackup enrol alice /storage/first --reseller
if [[ $1 = orphan-sftp ]];then
 sh /tests/sftp.sh prepare
 echo '{"cold":"/storage/accounts","remote":"sftp:lab:/storage"}' >/etc/thebackup/destinations
 thebackup add-copy alice mirror sftp:lab:/storage/mirror
else
 thebackup add-copy alice mirror /storage/mirror
fi
start
age(){
 perl -MPOSIX=strftime -e 'print strftime("%Y-%m-%d %H:%M:%S",gmtime(time-$ARGV[0]*86400))' "$1" >/lab/date
 echo "$2" >/home/alice/site
 capture
}
rules(){ ctl root '{"Action":"orphanRules"}'; }
preview(){
 printf '{"Action":"previewOrphan","Account":"alice","HistoryID":"%s","OrphanDays":%s,"Reviewed":"%s"}' "$1" "$2" "${3:-}"
}
authorize(){
 ctl root "$1"|perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Orphan};
 print encode_json({Action=>"saveOrphan",Account=>$d->{Account},HistoryID=>$d->{ID},Approval=>$d->{Approval},Reviewed=>$d->{Revision},OrphanDays=>$d->{Days},Confirmation=>"EXPIRE alice ".substr($d->{ID},0,12)})'
}
waitstate(){
 for i in $(seq 600);do
  result=$(rules)
  if printf %s "$result" | EXPECT="$1" perl -MJSON::PP -0777 -ne 'my $j=decode_json($_)->{OrphanRules}[0];exit(($j->{State} eq $ENV{EXPECT} && ($ENV{EXPECT} ne "Scheduled" || $j->{Removed}==2)) ? 0 : 1)';then return;fi
  if [[ $result == *'"Review"'* || $result == *'"Blocked"'* ]];then echo "unexpected stop";tail -5 /lab/server.log;exit 1;fi
  sleep .2
 done
 echo "missing transition to $1";exit 1
}
limits(){ ctl root "$(printf '{"Action":"queueLimits","Limits":{"Paused":%s,"Workers":2,"BackupWorkers":2}}' "$1")" >/dev/null; }
if [[ $1 = absent || $1 = orphan-sftp ]];then source /tests/orphan-absent.sh;exit;fi
age 240 protected
pinned=$(point)
ctl root "$(printf '{"Action":"annotate","Account":"alice","ID":"%s","Annotation":{"Pinned":true,"Note":"retain"}}' "$pinned")" >/dev/null
ctl root '{"Action":"policy","Account":"alice","Format":"tar.gz"}' >/dev/null
age 190 eligible
expired=$(point)
age 1 recent
kept=$(point)
old=$(histories root|field Histories.Entries.0.ID)
probe=$(preview "$old" 180)
deny ctl root "$probe"
record 202 second
deny ctl root "$probe"
ctl root "$(switch_request separateHistory 101)" >/dev/null
rm /lab/date
capture
live=$(point)
active=$(histories root|field Histories.Entries.0.ID)
livehash(){ (cd /storage;find accounts -type f ! -path '*/locks/*' -print0 |sort -z|xargs -0 sha256sum)|sha256sum; }
before=$(snapshot_hash)
current=$(livehash)
# Orphan browser fixture ready
deny ctl root "$(preview "$active" 180)"
deny ctl root "$(preview "$old" 0)"
deny ctl root "$(preview "$old" 36501)"
deny ctl alice "$probe"
deny ctl partner '{"Action":"orphanRules"}'
ctl root "$probe"|perl -MJSON::PP -0777 -ne '
 my $q=decode_json($_)->{Orphan};die if /\/storage|\.key|retain|RepositoryIDs/;
 die unless @{$q->{Locations}}==2;
 for(@{$q->{Locations}}){die $_->{Points} unless $_->{Points}==3 && $_->{Due}==1 && $_->{Protected}==1 && $_->{DuePoints}[0]{Archive} && length($_->{DuePoints}[0]{ShortID})==12}'
test "$(snapshot_hash)" = "$before"
form=$(authorize "$probe")
deny ctl partner "$form"
deny ctl root "${form/EXPIRE alice/EXPIRE bob}"
deny ctl root "${form/180/181}"
record 203 changed
deny ctl root "$form"
record 202 second
touch /var/cpanel/suspended/alice
deny ctl root "$form"
rm /var/cpanel/suspended/alice
mv /storage/mirror /storage/unavailable
deny ctl root "$form"
# Reject unrelated snapshots even inside a repository whose ID is valid.
cp -a /storage/unavailable /storage/mirror
key=$(perl -MJSON::PP -0777 -ne 'print decode_json($_)->{History}[0]{Copies}[0]{KeyID}' /etc/thebackup/alice.json)
test "${#key}" = 64
echo unrelated | /restic -r /storage/mirror -p "/etc/thebackup/$key.key" backup --host other --stdin --stdin-filename foreign --quiet
deny ctl root "$probe"
mv /storage/mirror /lab/foreign
mv /storage/unavailable /storage/mirror
test "$(snapshot_hash)" = "$before"
echo 'PASS: previews left both repositories untouched, original IDs protected mirror copies, active, suspended, reused and stale identities rejected'
limits true
ctl root "$form" >/dev/null
rev=$(rules|field OrphanRules.0.Revision)
pause=$(printf '{"Action":"pauseOrphan","Account":"alice","HistoryID":"%s","Reviewed":"%s"}' "$old" "$rev")
deny ctl alice "$pause"
ctl root "$pause" >/dev/null
deny ctl root "$pause"
deny ctl root "$form"
stop;start
test "$(rules|field OrphanRules.0.State)" = Paused
rev=$(rules|field OrphanRules.0.Revision)
ctl root "$(authorize "$(preview "$old" 180 "$rev")")" >/dev/null
touch /lab/stop
limits false
for i in $(seq 500);do if test -f /lab/checking;then break;fi;sleep .1;done
test -f /lab/checking
# A paused integrity read reserves the former identity only. The new
# customer must be able to browse and run a real export in parallel.
deny ctl root "$(source_request historyPoints 101)"
deny ctl root "$(switch_request selectHistory 101)"
ctl alice "$(printf '{"Action":"browse","Account":"alice","ID":"%s","Path":"homedir"}' "$live")" >/dev/null
ctl alice "$(printf '{"Action":"download","Account":"alice","ID":"%s","Path":"homedir/public_html/index.html"}' "$live")" >/dev/null
waitjob Completed
download=$(printf '{"Action":"fetch","Account":"alice","ID":"%s"}' "$(printf %s "$result"|field State.Jobs.0.ID)")
test "$(ctl alice "$download")" = second
echo 'PASS: historical selection locked during cleanup while the live user browsed and exported the replacement data'
kill -KILL "$pid"
wait "$pid" || test "$?" = 137
unset pid
rm /lab/stop
start
waitstate Interrupted
test ! -e /lab/forgot
test "$(snapshot_hash)" = "$before"
echo 'PASS: pause persisted, service loss stopped the pending authorization and restart did not replay deletion'
rev=$(rules|field OrphanRules.0.Revision)
touch /lab/defer-primary
ctl root "$(authorize "$(preview "$old" 180 "$rev")")" >/dev/null
waitstate Review
stop;start
test "$(rules|field OrphanRules.0.State)" = Review
test "$(rules|field OrphanRules.0.Removed)" = 1
test "$(wc -l </lab/forgot)" = 1
rev=$(rules|field OrphanRules.0.Revision)
ctl root "$(preview "$old" 180 "$rev")"|perl -MJSON::PP -0777 -ne 'my ($p,$m)=@{decode_json($_)->{Orphan}{Locations}};die unless $p->{Due}==1 && !$m->{Due}'
echo 'PASS: interrupted multi-store expiry stopped after the mirror, restart required fresh review of only the remaining primary'
rm /lab/defer-primary
ctl root "$(authorize "$(preview "$old" 180 "$rev")")" >/dev/null
waitstate Scheduled
test "$(wc -l </lab/forgot)" = 2
test "$(grep -c '^2$' /lab/forgot)" = 2
stop;start
test "$(rules|field OrphanRules.0.Removed)" = 2
test "$(histories root|field Histories.Entries.1.Count)" = 2
for label in "" mirror;do
 listing=$(ctl root "$(source_request historyPoints 101 "$label")")
 printf %s "$listing"|EXPIRED="$expired" PINNED="$pinned" KEPT="$kept" perl -MJSON::PP -0777 -ne '
 my $rows=decode_json($_)->{HistoryPoints};die unless @$rows==2 && $rows->[0]{Archive}{Snapshot} && !$rows->[1]{Archive};
 die if grep {$_->{ID} eq $ENV{EXPIRED}} @$rows'
 test "$(extract 101 "$label")" = recent
 first=$(printf %s "$listing"|field HistoryPoints.1.ID)
 test "$(ctl root "$(source_request historyDownload 101 "$label" "$first" homedir/public_html/index.html)")" = protected
done
test "$(status alice|field State.Points.0.ID)" = "$live"
test "$(livehash)" = "$current"
test "$(cat /home/bob/untouched)" = sibling
test "$(wc -l </lab/forgot)" = 2
echo 'PASS: expired exactly one paired archive per store, retained pinned and recent content verified on both, no live or neighbour changes'
