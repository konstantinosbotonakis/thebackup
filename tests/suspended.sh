#!/bin/bash
# WHM suspends an account. Its own schedule and alarms wait without a word, and
# go on by themselves later. Nothing here delivers email.
set -Eeuo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/{users,suspended}
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob carol;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=root\n' >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
user=${@: -2:1}
echo "$user" >>/lab/captures
while test -e "/lab/block-$user";do sleep .1;done
mkdir -p "${!#}/cpmove-$user/homedir"
echo "$user" >"${!#}/cpmove-$user/homedir/index.php"
SCRIPT
rm -f /usr/sbin/sendmail
printf '#!/bin/sh\ncat >>/lab/mail\n' >/usr/sbin/sendmail
chmod 755 /usr/local/cpanel/scripts/pkgacct /usr/sbin/sendmail
for u in alice bob carol;do thebackup enrol "$u" "/tmp/$u-store" >/dev/null;done
start(){
 thebackup serve 2>>/lab/log &
 pid=$!
 for i in $(seq 100);do if thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
trap 'echo "failed at line $LINENO: $BASH_COMMAND";tail -5 /lab/log' ERR
ctl(){ printf '%s' "$1"|thebackup ctl; }
field(){ perl -MJSON::PP -0777 -ne "my \$d=decode_json(\$_);my \$v=$1;print \$v//''"; }
# The cleanup and the check after a scheduled backup have a test of their own.
# Here they only have to end, because settings cannot change while they run.
jobs(){ ctl "{\"Action\":\"status\",\"Account\":\"$1\"}"|field "join ' ',map{\"\$_->{Action}:\$_->{State}\"}grep{!(\$_->{Action}=~/^(compact|check)\$/&&\$_->{State} eq 'Completed')}@{\$d->{State}{Jobs}}"; }
listed(){ ctl '{"Action":"list"}'|field 'join " ",map{$_->{Name}.($_->{Suspended}?":suspended":"").($_->{Failed}?":failed":"")}@{$d->{Accounts}}'; }
until_jobs(){ for i in $(seq 500);do if [[ $(jobs "$1") = "$2" ]];then return;fi;sleep .15;done;echo "$1: $(jobs "$1"), expected $2";return 1; }
alarms(){ ctl '{"Action":"monitoring"}'|field '$d->{Monitoring}{Critical}'; }
old(){ ctl '{"Action":"queue"}'|field 'join " ",map{$_->{Account}}@{$d->{Queue}{Warnings}}'; }
suspend(){ echo unpaid >"/var/cpanel/suspended/$1";echo SUSPENDED=1 >>"/var/cpanel/users/$1"; }
unsuspend(){ rm "/var/cpanel/suspended/$1";sed -i /SUSPENDED/d "/var/cpanel/users/$1"; }
# Midnight must not pass during the test, so use a place where it is about noon.
zone=$(printf 'Etc/GMT%+d' $((10#$(date -u +%H)-12)))
nightly(){ ctl "{\"Action\":\"policy\",\"Account\":\"$1\",\"Schedule\":\"00:00\",\"Calendar\":{\"Zone\":\"$zone\"},\"AlertEmail\":\"ops@example.test\",\"Monitor\":{\"GapMinutes\":${2:-0}}}" >/dev/null; }

suspend alice
start
ctl '{"Action":"saveMonitorDelivery","Delivery":{"Email":"ops@example.test","Frequency":"immediate"}}' >/dev/null
ctl '{"Action":"queuePolicy","Account":"alice","QueuePolicy":{"StaleHours":1}}' >/dev/null
nightly alice 5
nightly bob
until_jobs bob scheduled:Completed
test "$(listed)" = 'alice:suspended bob carol'
# Across a restart, the alarm of five minutes is due since an hour ago. Wait
# until the monitor and the schedules were looked at again.
stop
state=/var/lib/thebackup/$(field '$d->{ID}' </etc/thebackup/alice.json)/state.json
since=$(date -u -d "@$(($(date +%s)-3600))" +%Y-%m-%dT%H:%M:%SZ)
sed -i -E "s/\"MonitorSince\":\"[^\"]+\"/\"MonitorSince\":\"$since\"/" "$state"
test "$(field '$d->{MonitorSince}' <"$state")" = "$since"
start
sleep $((75-$(date +%S | sed s/^0//)))
test -z "$(jobs alice)"
test "$(alarms)" = 0
test -z "$(old)"
test ! -e /lab/mail
test "$(cat /lab/captures)" = bob
echo 'PASS: a suspended account has no jobs, no alarm and no email'

result=$(ctl '{"Action":"batchBackup","Targets":["alice","carol"]}'|field 'join "|",map{$_->{Queued}?"queued":$_->{Reason}}@{$d->{Batch}}')
test "$result" = 'Suspended in WHM. Backups are paused.|queued'
until_jobs carol backup:Completed
if ctl '{"Action":"backup","Account":"alice"}' >/lab/reply 2>&1;then echo 'a backup of a suspended account was accepted';exit 1;fi
grep -q 'This account is suspended in WHM' /lab/reply
test -z "$(jobs alice)"
test ! -e /lab/mail
echo 'PASS: a backup by hand is refused with the reason'

# Its own backups pause. A shared job that asks for suspended accounts does not.
group='{"Plan":{"Name":"Parked","Scope":{"Parts":["home"]}},"Filter":{"Status":"suspended","All":true}}'
ctl "{\"Action\":\"saveGroup\",\"Group\":$group}" >/dev/null
saved=$(ctl '{"Action":"groupJobs"}'|perl -MJSON::PP -0777 -ne 'print encode_json(decode_json($_)->{Groups}[0])')
approval=$(ctl "{\"Action\":\"previewGroup\",\"Group\":$saved}"|field '$d->{GroupPreview}{Approval}')
ctl "{\"Action\":\"runGroup\",\"Group\":$saved,\"Approval\":\"$approval\"}" >/dev/null
for i in $(seq 100);do if [[ $(jobs alice) = backup:Completed* ]];then break;fi;sleep .2;done
[[ $(jobs alice) = backup:Completed* ]]
echo 'PASS: a shared job for suspended accounts still runs'

before=$(jobs alice)
unsuspend alice
until_jobs alice "scheduled:Completed $before"
test "$(alarms)" = 0
nightly alice
test "$(listed|cut -d' ' -f1)" = alice
stop;start
sleep 2
test "$(jobs alice)" = "scheduled:Completed $before"
test ! -e /lab/mail
echo 'PASS: an active account makes up for one run and goes on'

# WHM suspends an account in the middle of its nightly backup.
touch /lab/block-carol
nightly carol
until_jobs carol 'scheduled:Running backup:Completed'
suspend carol
rm /lab/block-carol
until_jobs carol 'scheduled:Cancelled backup:Completed'
[[ $(listed) = *carol:suspended ]]
unsuspend carol
until_jobs carol 'scheduled:Completed scheduled:Cancelled backup:Completed'
test ! -e /lab/mail
echo 'PASS: a backup that a suspension stopped is made up without an alarm'

# Nobody can back up an account that was deleted in WHM.
adduser -D dave
printf 'STARTDATE=123\nOWNER=root\n' >/var/cpanel/users/dave
stop
thebackup enrol dave /tmp/dave-store >/dev/null
start
ctl '{"Action":"queuePolicy","Account":"dave","QueuePolicy":{"StaleHours":1}}' >/dev/null
test "$(old)" = dave
deluser dave
rm /var/cpanel/users/dave
test -z "$(old)"
echo 'PASS: no warning about the backups of a deleted account'
