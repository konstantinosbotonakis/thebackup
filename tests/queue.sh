#!/bin/bash
# Inject failures only in this container's synthetic cPanel command and
# restic wrapper. Every repository operation uses the real storage engine.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
export PATH=/usr/local/thebackup:$PATH
for u in alice bob carol;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=root\n' >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
user=${@: -2:1}
echo "$user" >>/tmp/order
while test -e "/tmp/block-$user";do sleep .1;done
if test -e /tmp/once;then rm /tmp/once;exit 1;fi
if test -e /tmp/persistent;then exit 1;fi
dest="${!#}/cpmove-$user"
mkdir -p "$dest/homedir"
echo "$user" >"$dest/homedir/index.php"
SCRIPT
cat >/usr/local/thebackup/restic <<'SCRIPT'
#!/bin/bash
set -eu
if [[ $1 == copy && -f /tmp/copy-failure ]];then
 rm /tmp/copy-failure
 exit 1
fi
if [[ $1 == tag && -f /tmp/no-ack ]];then
 rm /tmp/no-ack
 /restic "$@"
 exit 1
fi
exec /restic "$@"
SCRIPT
chmod +x /usr/local/cpanel/scripts/pkgacct /usr/local/thebackup/restic
for u in alice bob carol;do thebackup enrol "$u" "/tmp/$u-store";done
thebackup add-copy alice mirror /tmp/mirror
start(){
 thebackup serve &
 pid=$!
 for i in $(seq 100);do
  if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi
  sleep .1
 done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
ctl(){ printf '%s' "$1" | thebackup ctl; }
limits(){ ctl "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":1,\"BackupWorkers\":1,\"Paused\":$1}}" >/dev/null; }
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected access";exit 1;fi; }
asuser(){ printf '%s' "$1" | su -s /bin/sh alice -c '/usr/local/thebackup/thebackup ctl'; }
get(){ FIELD=$1 perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{$ENV{FIELD}} // ""'; }
submit(){ ctl "{\"Action\":\"$2\",\"Account\":\"$1\",\"Enqueue\":true}" | get ID; }
change(){ ctl "{\"Action\":\"$1\",\"Account\":\"$2\",\"ID\":\"$3\",\"Priority\":\"${4:-}\"}" >/dev/null; }
waitjob(){
 local item=""
 for n in $(seq 400);do
  item=$(ctl "{\"Action\":\"status\",\"Account\":\"$1\"}" | EXPECT=$2 perl -MJSON::PP -0777 -ne 'for (@{decode_json($_)->{State}{Jobs}}){if ($_->{ID} eq $ENV{EXPECT}){print "$_->{State}/$_->{Attempt}";last}}')
  if [[ $item == "$3/"* ]];then
   if [[ -n ${4:-} ]];then test "$item" = "$3/$4";fi
   return
  fi
  if [[ $item != Queued/* && $item != Running/* && $item != Retrying/* ]];then break;fi
  sleep .15
 done
 echo "job $1 is $item, expected $3";exit 1
}
points(){ thebackup points "$@" | perl -MJSON::PP -0777 -ne 'print scalar @{decode_json($_)}'; }
start
deny asuser '{"Action":"queue"}'
deny asuser '{"Action":"queueLimits","Limits":{"Workers":1,"BackupWorkers":1}}'
deny asuser '{"Action":"queuePolicy","Account":"alice","QueuePolicy":{"Retries":3}}'
limits true
ctl '{"Action":"queuePolicy","Account":"alice","QueuePolicy":{"Backup":"normal","Retries":1,"DelaySeconds":8}}' >/dev/null
a=$(submit alice backup)
b=$(submit bob backup)
c=$(submit carol backup)
change priority carol "$c" high
change pauseJob bob "$b"
deny asuser "$(printf '{"Account":"alice","Action":"priority","ID":"%s","Priority":"high"}' "$a")"
deny submit alice backup
stop;start
ctl '{"Action":"queue"}' | grep -q '"Paused":true'
test ! -e /tmp/order
touch /tmp/block-carol
limits false
waitjob carol "$c" Running
for n in $(seq 100);do if test -s /tmp/order;then break;fi;sleep .1;done
test "$(head -1 /tmp/order)" = carol
check=$(submit carol check)
change cancel carol "$check"
waitjob carol "$check" Cancelled
waitjob carol "$c" Running
rm /tmp/block-carol
waitjob carol "$c" Completed 1
waitjob alice "$a" Completed 1
waitjob bob "$b" Queued
change resumeJob bob "$b"
waitjob bob "$b" Completed 1
test "$(paste -sd, /tmp/order)" = carol,alice,bob
echo 'PASS: persisted pause, worker cap, priority dispatch, per-account serialization and cancellation by ID'
touch /tmp/once
a=$(submit alice backup)
waitjob alice "$a" Retrying 1
stop;start
waitjob alice "$a" Completed 2
test "$(points alice)" = 2
test "$(grep -c ^alice /tmp/order)" = 3
echo 'PASS: failed packaging retried once across restart without duplicating a backup'
touch /tmp/copy-failure
a=$(submit alice backup)
waitjob alice "$a" Retrying 1
test "$(points alice)" = 3
change retryNow alice "$a"
waitjob alice "$a" Completed 2
test "$(points alice)" = 3
test "$(points alice mirror)" = 3
test "$(grep -c ^alice /tmp/order)" = 4
echo 'PASS: secondary outage retried only replication'
touch /tmp/no-ack
a=$(submit alice backup)
waitjob alice "$a" Completed 1
test "$(points alice)" = 4
test "$(grep -c ^alice /tmp/order)" = 5
echo 'PASS: lost publish acknowledgement reconciled by durable job ID'
touch /tmp/persistent
a=$(submit alice backup)
waitjob alice "$a" Retrying 1
change retryNow alice "$a"
waitjob alice "$a" Failed 2
deny change retryNow alice "$a"
test "$(points alice)" = 4
echo 'PASS: retries stop at the configured budget'
rm /tmp/persistent
ctl '{"Action":"policy","Account":"alice","Retention":{"Last":2}}' >/dev/null
oldest=$(ctl '{"Action":"status","Account":"alice"}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[-1]{ID}')
touch /tmp/block-alice
a=$(submit alice backup)
waitjob alice "$a" Running
d=$(ctl "$(printf '{"Account":"alice","Action":"download","Enqueue":true,"ID":"%s","Path":"homedir/index.php"}' "$oldest")" | get ID)
rm /tmp/block-alice
waitjob alice "$a" Completed
waitjob alice "$d" Completed
test "$(points alice)" = 3
a=$(submit alice backup)
waitjob alice "$a" Completed
test "$(points alice)" = 2
echo 'PASS: retention preserved a queued download source and released it after completion'
touch /tmp/block-alice
a=$(submit alice backup)
waitjob alice "$a" Running
stop
rm /tmp/block-alice
start
waitjob alice "$a" Interrupted 1
echo 'PASS: a stopped service does not look like a cancelled backup'
count(){ ctl '{"Action":"status","Account":"carol"}' | perl -MJSON::PP -0777 -ne 'print scalar grep {$_->{Action} eq "scheduled"} @{decode_json($_)->{State}{Jobs}}'; }
# A time of today that has passed starts a backup at once, and the next line
# would interrupt it. So use a place where it is about noon.
zone=$(printf 'Etc/GMT%+d' $((10#$(date -u +%H)-12)))
ctl "$(printf '{"Action":"policy","Account":"carol","Schedule":"23:30","Calendar":{"Zone":"%s"}}' "$zone")" >/dev/null
stop
test "$(stat -c %a /var/lib/thebackup/schedules-seen)" = 600
touch -d "@$(($(date +%s)-172800))" /var/lib/thebackup/schedules-seen
start
for n in $(seq 100);do if test "$(count)" = 1;then break;fi;sleep .1;done
c=$(ctl '{"Action":"status","Account":"carol"}' | get ID)
waitjob carol "$c" Completed 1
stop;start
sleep 1
test "$(count)" = 1
echo 'PASS: a run time that passed while the service was off is made up once'
