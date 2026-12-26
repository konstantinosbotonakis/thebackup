#!/bin/bash
# Real account crontabs inside a disposable container. Never start crond.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
test ! -e /run/crond.pid
mkdir -p /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup /tmp/seed-cache
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH XDG_CACHE_HOME=/tmp/seed-cache
crontab -V
for u in alice bob partner;do
 if [[ -f /etc/alpine-release ]];then adduser -D "$u";else useradd -m "$u";fi
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cp /etc/cron.deny /tmp/deny-initial
cat >/usr/local/cpanel/bin/whmapi1 <<'PL'
#!/usr/bin/perl
use strict;
use JSON::PP;
die unless join(" ",@ARGV) eq "--output=json --input=json uapi_cpanel";
my $p=decode_json(do { local $/; <STDIN> });
die unless $p->{'cpanel.user'} eq 'alice' && $p->{'cpanel.module'} eq 'Features' && $p->{'cpanel.function'} eq 'has_feature' && $p->{name} eq 'cron';
print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>1,errors=>undef,data=>(-e "/tmp/no-cron"?0:1)}}});
PL
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
user=${@: -2:1}
dest="${!#}/cpmove-$user"
mkdir -p "$dest"/{homedir,cron}
crontab -u bob -l >"$dest/cron/bob"
if test -f /tmp/link;then
 ln -s bob "$dest/cron/$user"
elif test -f /tmp/invalid;then
 printf '90 25 * * * /bin/echo reject_me\n' >"$dest/cron/$user"
else
 crontab -u "$user" -l >"$dest/cron/$user"
fi
SCRIPT
chmod +x /usr/local/cpanel/{bin/whmapi1,scripts/pkgacct}
cat >/tmp/original <<'TABLE'
# archived
MAILTO=""
@hourly /bin/echo hourly
30 4 * * * /bin/echo archived
@reboot /bin/echo boot
PATH=/usr/bin:/bin
0 2 * * * /bin/echo early
TABLE
cat >/tmp/current <<'TABLE'
# existing
MAILTO=""
0 * * * * /bin/echo hourly
0 4 * * * /bin/echo archived
15 8 * * MON /bin/echo current_label
PATH=/bin
TABLE
printf '15 10 * * * /bin/echo other_user\n' >/tmp/sibling
crontab -u alice /tmp/original
crontab -u bob /tmp/sibling
thebackup enrol alice /tmp/repo-alice --reseller
start(){
 thebackup serve 2>>/tmp/service-log &
 pid=$!
 for i in $(seq 100); do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
start
trap 'kill "$pid";wait "$pid"' EXIT
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
denied(){ if ctl "$1" "$2" >/dev/null 2>&1;then echo 'Unexpected access';exit 1;fi; }
waitjob(){
 for n in $(seq 200);do
  status=$(ctl root '{"Action":"status","Account":"alice"}')
  current=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]]; then echo "got $current instead of $1";tail -5 /tmp/service-log;exit 1;fi
  sleep .2
 done
 exit 1
}
limits(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
jobid(){ printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}'; }
snapshot(){
 ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
 waitjob Completed
 point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
 review=$(printf '{"Action":"cronReview","Account":"alice","ID":"%s"}' "$point")
}
selectjob(){
 ctl "$1" "$review" | POINT="$point" MODE="$2" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Cron};
 my $replace=($ENV{MODE} eq "replace");
 print encode_json({Account=>"alice",Action=>"restoreCron",ID=>$ENV{POINT},Overwrite=>$replace?JSON::PP::true:JSON::PP::false,Cron=>{Revision=>$d->{Revision},Selected=>$replace?[]:[2],Confirm=>JSON::PP::true}});'
}
undojob(){ printf '{"Account":"alice","Action":"undoCron","ID":"%s"}' "$(jobid)"; }
check(){ crontab -u alice -l >/tmp/actual;cmp "$1" /tmp/actual; }
snapshot
crontab -u alice /tmp/current
denied alice "$review"
denied partner "$review"
ctl root '{"Action":"policy","Account":"alice","CronRecovery":true}' >/dev/null
denied partner "$review"
denied bob "$review"
touch /tmp/no-cron
denied alice "$review"
rm /tmp/no-cron
printf 'alice\n' >>/etc/cron.deny
denied alice "$review"
cp /tmp/deny-initial /etc/cron.deny
ctl alice "$review" | perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Cron};
 die unless join(",",map {$_->{Status}} @{$d->{Jobs}}) eq "present,rescheduled,missing,environment";
 die if $d->{Backup}{Text}=~/other_user/;'
echo 'PASS: cron account permissions, feature restriction, system deny list and per-job review'
merge=$(selectjob alice add)
denied root "$merge"
denied alice "$(printf '%s' "$merge" | sed 's/"Confirm":true/"Confirm":false/')"
limits true
ctl alice "$merge" >/dev/null
touch /tmp/no-cron
limits false
waitjob Failed
rm /tmp/no-cron
check /tmp/current
limits true
ctl alice "$merge" >/dev/null
sed 's/current_label/changed_label/' /tmp/current >/tmp/changed
crontab -u alice /tmp/changed
limits false
waitjob Conflict
check /tmp/changed
denied alice "$merge"
crontab -u alice /tmp/current
echo 'PASS: queued cron recovery rechecked feature access and protected later edits'
ctl alice "$merge" >/dev/null
waitjob Completed
sed '/^PATH=/i @reboot /bin/echo boot' /tmp/current >/tmp/merged
check /tmp/merged
denied alice "$merge"
undo=$(undojob)
file=$(find /var/lib/thebackup -name "cronundo-$(jobid)" -type f)
test "$(stat -c %a "$file")" = 600
if grep -REq 'current_label|/bin/echo|other_user' /var/lib/thebackup /tmp/service-log;then echo 'Unprotected cron content';exit 1;fi
if [[ $status == *'/bin/echo'* || $status == *'"Selected"'* ]];then exit 1;fi
denied partner "$undo"
denied root "$undo"
kill "$pid";wait "$pid";start
ctl alice "$undo" >/dev/null
waitjob Completed
check /tmp/current
test ! -f "$file"
denied alice "$undo"
echo 'PASS: real Cronie merge, command privacy, encrypted undo after restart and replay refusal'
ctl root "$(selectjob root replace)" >/dev/null
waitjob Completed
check /tmp/original
undo=$(undojob)
crontab -u alice /tmp/changed
ctl root "$undo" >/dev/null
waitjob Conflict
check /tmp/changed
crontab -u alice -r
ctl alice "$(selectjob alice replace)" >/dev/null
waitjob Completed
check /tmp/original
ctl alice "$(undojob)" >/dev/null
waitjob Completed
if crontab -u alice -l 2>/tmp/absent;then exit 1;fi
grep -qx 'no crontab for alice' /tmp/absent
echo 'PASS: full cron restore, post-restore edit guard and exact undo to an absent table'
# The administrator puts the account in a jail between a restore and its undo.
printf 'SHELL=/bin/bash\n5 5 * * * /bin/echo free\n' >/tmp/free
crontab -u alice /tmp/free
ctl alice "$(selectjob alice replace)" >/dev/null
waitjob Completed
login=$(awk -F: '$1=="alice"{print $7}' /etc/passwd)
sed -i 's#^\(alice:.*:\)[^:]*$#\1/usr/local/cpanel/bin/jailshell#' /etc/passwd
undo=$(undojob)
ctl alice "$undo" >/dev/null
waitjob Failed
[[ $status = *'different shell'* ]]
check /tmp/original
sed -i "s#^\(alice:.*:\)[^:]*\$#\1$login#" /etc/passwd
ctl alice "$undo" >/dev/null
waitjob Completed
check /tmp/free
echo 'PASS: an undo does not lead out of a jail that came after the restore'
crontab -u alice /tmp/current
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Cron only","Scope":{"Parts":["cron"]}}}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[0]{ID}')
test "${#plan}" = 64
ctl root "$(printf '{"Action":"backup","Account":"alice","PlanID":"%s"}' "$plan")" >/dev/null
waitjob Completed
partial=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $pt=decode_json($_)->{State}{Points}[0];die unless $pt->{Partial} && join(",",@{$pt->{Parts}}) eq "cron";print $pt->{ID}')
test "${#partial}" = 64
partialreview=$(printf '{"Action":"cronReview","Account":"alice","ID":"%s"}' "$partial")
ctl alice "$partialreview" | perl -MJSON::PP -0777 -ne 'my $d=decode_json($_)->{Cron};die unless $d->{Current}{Text} eq $d->{Backup}{Text}'
denied partner "$partialreview"
other=$(ctl partner '{"Action":"status","Account":"alice"}')
[[ $other != *"$partial"* ]]
sed -i 's/STARTDATE=123/STARTDATE=456/' /var/cpanel/users/alice
denied root "$partialreview"
denied alice "$partialreview"
sed -i 's/STARTDATE=456/STARTDATE=123/' /var/cpanel/users/alice
echo 'PASS: cron-only recovery point visibility and account recreation checks'
touch /tmp/invalid
snapshot
ctl root "$(selectjob root replace)" >/dev/null
waitjob Failed
check /tmp/current
rm /tmp/invalid
touch /tmp/link
snapshot
denied root "$review"
crontab -u bob -l >/tmp/bob
cmp /tmp/bob /tmp/sibling
check /tmp/current
test -z "$(find /var/lib/thebackup -name 'cronwork-*' -print)"
test ! -e /root/.cache/crontab/crontab.alice.bak
if grep -q 'reject_me' /tmp/service-log;then exit 1;fi
echo 'PASS: invalid table and linked sibling rejected, both accounts unchanged'
