#!/bin/bash
# Old backups expire in every storage place. A scheduled backup is followed by
# the cleanup that frees their space and by the full check, when they are due.
set -Eeuo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
adduser -D alice
printf 'STARTDATE=123\nOWNER=root\n' >/var/cpanel/users/alice
# Every backup has 4 MiB of its own.
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
home="${!#}/cpmove-${@: -2:1}/homedir"
mkdir -p "$home"
head -c 4194304 /dev/urandom >"$home/data"
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct
thebackup enrol alice /srv/main >/dev/null
thebackup add-copy alice second /srv/second >/dev/null
start(){
 thebackup serve 2>>/lab/log &
 pid=$!
 for i in $(seq 100);do if thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
trap 'echo "failed at line $LINENO: $BASH_COMMAND";jobs;tail -5 /lab/log' ERR
ctl(){ printf '%s' "$1"|thebackup ctl; }
field(){ perl -MJSON::PP -0777 -ne "my \$d=decode_json(\$_);my \$v=$1;print \$v//''"; }
status(){ ctl '{"Action":"status","Account":"alice"}'; }
jobs(){ status|field 'join " ",map{"$_->{Action}:$_->{State}"}@{$d->{State}{Jobs}}'; }
until_jobs(){ for i in $(seq 500);do if [[ $(jobs) = "$1" ]];then return;fi;sleep .15;done;echo "$(jobs), expected $1";return 1; }
run(){ # action, result
 local before;before=$(jobs)
 ctl "{\"Action\":\"$1\",\"Account\":\"alice\"}" >/dev/null
 until_jobs "$1:$2${before:+ $before}"
}
points(){ thebackup points alice ${1:+"$1"}|field 'scalar @$d'; }
origins(){ thebackup points alice ${1:+"$1"}|field 'join " ",map{$_->{Original}}@$d'; }
size(){ find "$1/data" -type f -exec cat {} +|wc -c; }
mib=1048576
# Midnight must not pass during the test, so use a place where it is about noon.
zone=$(printf 'Etc/GMT%+d' $((10#$(date -u +%H)-12)))
nightly(){ ctl "{\"Action\":\"policy\",\"Account\":\"alice\",\"Schedule\":\"$1\",\"Calendar\":{\"Zone\":\"$zone\"},\"Retention\":{\"Last\":2}}" >/dev/null; }

start
ctl '{"Action":"policy","Account":"alice","Retention":{"Last":2}}' >/dev/null
for i in 1 2 3 4;do run backup Completed;done
test "$(points)" = 2
test "$(origins second)" = "$(origins)"
echo 'PASS: old backups expire in the main place and in the second copy'
# By hand nothing else runs, and the space is still in use.
test "$(jobs)" = 'backup:Completed backup:Completed backup:Completed backup:Completed'
test "$(size /srv/main)" -ge $((16*mib))
test "$(size /srv/second)" -ge $((16*mib))

nightly 00:00
for i in $(seq 500);do if [[ $(jobs) = *'compact:Completed'* && $(jobs) = *'check:Completed'* ]];then break;fi;sleep .15;done
[[ $(jobs) = *':Completed scheduled:Completed backup:Completed backup:Completed backup:Completed backup:Completed' ]]
test "$(size /srv/main)" -lt $((9*mib))
test "$(size /srv/second)" -lt $((9*mib))
test "$(points)" = 2
test "$(origins second)" = "$(origins)"
[[ $(status|field '$d->{State}{Checked}') = "$(date -u +%Y)"* ]]
echo 'PASS: a scheduled backup is followed by the cleanup and a full check of both places'

before=$(jobs)
stop
start
nightly 00:01
until_jobs "scheduled:Completed $before"
sleep 2
test "$(jobs)" = "scheduled:Completed $before"
echo 'PASS: they wait for their next turn, also after a restart'

pack=$(find /srv/second/data -type f -size +1000k|sort|sed -n 1p)
chmod u+w "$pack"
printf broken|dd of="$pack" bs=1 seek=1000 conv=notrunc status=none
run check Failed
[[ $(status|field '$d->{State}{Jobs}[0]{Problem}') = 'The integrity check failed.'* ]]
grep -q 'second: restic check failed' /lab/log
test "$(points)" = 2
echo 'PASS: the full check finds damage in the second copy'
