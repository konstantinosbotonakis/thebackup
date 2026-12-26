#!/bin/bash
# Every cPanel account starts without backups. The administrator switches
# accounts on and off, and decides what happens with accounts created later.
set -Eeuo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
mkdir -p /usr/local/thebackup /usr/local/cpanel/{scripts,bin,whostmgr/addonfeatures} /run/thebackup /var/cpanel/{users,suspended}
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
account(){
 adduser -D "$1"
 echo "site of $1" >"/home/$1/index.html"
 printf 'USER=%s\nDNS=%s.example.test\nSTARTDATE=%s\nOWNER=root\n' "$1" "$1" "$2" >"/var/cpanel/users/$1"
}
for u in alice bob carol parked;do account "$u" 123;done
echo 'SUSPENDED=1' >>/var/cpanel/users/parked
# cPanel keeps its defaults beside the accounts.
printf 'STARTDATE=1\nOWNER=root\n' >/var/cpanel/users/system
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
name="${@: -2:1}" dest="${!#}/cpmove-${@: -2:1}"
echo "$name" >>/tmp/captures
while test -e "/tmp/slow-$name";do sleep .1;done
mkdir -p "$dest"/{homedir,cp}
cp -a "/home/$name/." "$dest/homedir/"
cp "/var/cpanel/users/$name" "$dest/cp/$name"
SCRIPT
cat >/usr/local/cpanel/bin/whmapi1 <<'SCRIPT'
#!/bin/sh
case "$2 $4" in
 'add_override_features_for_user features={"thebackup":"1"}'|'remove_override_features_for_user features=["thebackup"]')
  file=/var/cpanel/users/${3#user=}
  sed -i '/^FEATURE-THEBACKUP=/d' "$file"
  case $2 in add*) echo FEATURE-THEBACKUP=1 >>"$file";;esac
  echo "$2 $3" >>/tmp/icon-log
  echo '{"metadata":{"result":1,"reason":"OK"}}'
  exit;;
esac
test "$*" = "--output=json get_disk_usage" || exit 1
echo '{"metadata":{"result":1,"reason":"OK"},"data":{"accounts":[{"user":"alice","blocks_used":2048},{"user":"bob","blocks_used":"4096"},{"user":"carol","blocks_used":null}]}}'
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct /usr/local/cpanel/bin/whmapi1
start(){
 rm -f /run/thebackup/panel.sock
 thebackup serve 2>>/tmp/service.log &
 pid=$!
 for i in $(seq 100);do if test -S /run/thebackup/panel.sock;then break;fi;sleep .1;done
}
stop(){ kill "$pid";wait "$pid"||:; }
trap 'echo "failed at line $LINENO: $BASH_COMMAND"' ERR
trap 'code=$?;kill "$pid" 2>/dev/null||:;if test "$code" != 0;then tail -n 8 /tmp/service.log;fi' EXIT
ctl(){ printf '%s' "$1"|thebackup ctl >/tmp/reply||{ cat /tmp/reply >&2;return 1; };cat /tmp/reply; }
refuse(){ if ctl "$2" >/tmp/out 2>&1;then echo "unexpected success ${BASH_LINENO[0]}";exit 1;fi;grep -q "$1" /tmp/out||{ cat /tmp/out;exit 1; }; }
field(){ perl -MJSON::PP -0777 -ne "my \$d=decode_json(\$_);my \$v=$1;print \$v//''"; }
job(){ ctl "{\"Action\":\"status\",\"Account\":\"$1\"}"|field '$d->{State}{Jobs}[0]{State}'; }
finish(){
 for i in $(seq 240);do
  now=$(job "$1")
  if [[ $now = "${2:-Completed}" ]];then return;fi
  [[ $now = Queued || $now = Running ]]||{ echo "job $now";exit 1; }
  sleep .2
 done
 exit 1
}
choices(){ ctl '{"Action":"accountChoices"}'; }
row(){ choices|field "do{my (\$a)=grep{\$_->{Name} eq '$1'}@{\$d->{Choices}{Accounts}};join '|',map{\$a->{\$_}//''}qw(Domain Bytes Count On Known Issue Problem)}"; }
echo 'thebackup:TheBackup' >/usr/local/cpanel/whostmgr/addonfeatures/thebackup
icon(){ sed -n 's/^FEATURE-THEBACKUP=//p' "/var/cpanel/users/$1"; }
shows(){ for i in $(seq 50);do if test "$(icon "$1")" = "$2";then return;fi;sleep .1;done;echo "icon of $1: $(icon "$1")";exit 1; }
start
# Nothing is on, and the list holds accounts only.
test "$(choices|field 'join " ",map{$_->{Name}}@{$d->{Choices}{Accounts}}')" = 'alice bob carol parked'
test "$(ctl '{"Action":"list"}'|field '$d->{Others}')" = 4
test "$(row alice)" = 'alice.example.test|2097152|||||'
test "$(row bob)" = 'bob.example.test|4194304|||||'
test "$(row carol)" = 'carol.example.test||||||'
[[ $(row parked) = *'Suspended in WHM.'* ]]
test ! -e /tmp/captures
approval=$(choices|field '$d->{GroupProfiles}{local}')
# Four o'clock must not pass during the test, so use a place where it is about noon.
zone=$(printf 'Etc/GMT%+d' $((10#$(date -u +%H)-12)))
nightly="\"Destination\":\"local\",\"Approval\":\"$approval\",\"Schedule\":\"04:00\",\"Calendar\":{\"Zone\":\"$zone\"},\"Retention\":{\"Last\":2,\"Daily\":7}"
on(){ printf '{"Action":"switchOn","Account":"%s",%s}' "$1" "${2:-$nightly}"; }
# Customers can neither look nor change anything.
for op in accountChoices switchOn switchOff newAccountsOn newAccountsOff;do
 if printf '{"Action":"%s","Account":"alice"}' "$op"|su -s /bin/sh alice -c 'thebackup ctl' >/dev/null 2>&1;then exit 1;fi
done
refuse 'invalid request' "$(on alice "${nightly/04:00/4:00}")"
refuse 'changed' "$(on alice "${nightly/$approval/$(printf %064d 0)}")"
test ! -e /etc/thebackup/alice.json
refuse 'suspended in WHM' "$(on parked)"
# Two accounts start. The other two stay untouched.
ctl "$(on alice)" >/dev/null
ctl "$(on bob)" >/dev/null
refuse 'already on' "$(on alice)"
finish alice;finish bob
[[ $(row alice) = 'alice.example.test|2097152|1|'*'|'*'||' && $(row alice) != *'|||||' ]]
test "$(sort /tmp/captures|tr '\n' ' ')" = 'alice bob '
test "$(ls /etc/thebackup/*.json|wc -l)" = 2
test "$(ctl '{"Action":"list"}'|field '$d->{Others}')" = 2
test "$(ctl '{"Action":"status","Account":"alice"}'|field 'join "|",$d->{State}{Schedule},$d->{State}{Calendar}{Zone},$d->{State}{Retention}{Daily}')" = "04:00|$zone|7"
# These backups open without a key, because nobody asked for encryption.
RESTIC_CACHE_DIR=/tmp/c restic -r /var/lib/thebackup/repositories/alice --insecure-no-password snapshots >/dev/null
# Their customers see the icon and may bring back files, email and databases.
shows alice 1;shows bob 1
test "$(icon carol)$(icon parked)" = ''
test "$(printf '{"Action":"status","Account":"alice"}'|su -s /bin/sh alice -c 'thebackup ctl'|field 'join "",map{$d->{State}{$_}?1:0}qw(OriginalRestore MailRecovery DatabaseRecovery MySQLReplace PostgresRecovery PostgresReplace OnDemand DNSRecovery CronRecovery SSLRecovery FTPRecovery)')" = 11111100000
echo 'PASS: accounts start without backups and the administrator switches them on'
# Off stops a running backup, keeps the old ones and refuses new ones.
touch /tmp/slow-alice
ctl '{"Action":"backup","Account":"alice"}' >/dev/null
for i in $(seq 100);do if test "$(job alice)" = Running;then break;fi;sleep .1;done
ctl '{"Action":"switchOff","Account":"alice"}' >/dev/null
rm /tmp/slow-alice
for i in $(seq 100);do if test "$(job alice)" != Running;then break;fi;sleep .1;done
[[ $(job alice) = Cancelled || $(job alice) = Interrupted || $(job alice) = Failed ]]
refuse 'Backups are off' '{"Action":"backup","Account":"alice"}'
test "$(ctl '{"Action":"list"}'|field 'join " ",map{$_->{Name}.($_->{Off}?":off":":on").$_->{Count}}@{$d->{Accounts}}')" = 'alice:off1 bob:on1'
test -z "$(ctl '{"Action":"status","Account":"alice"}'|field '$d->{Protection}{Next}'|grep -v 0001||:)"
id=$(ctl '{"Action":"status","Account":"alice"}'|field '$d->{State}{Points}[0]{ID}')
ctl "$(printf '{"Action":"copy","Account":"alice","Path":"homedir/index.html","ID":"%s"}' "$id")" >/dev/null
finish alice
grep -qx 'site of alice' /home/alice/TheBackup-*/index.html
stop;start
[[ $(ctl '{"Action":"list"}'|field 'join " ",map{$_->{Off}?1:0}@{$d->{Accounts}}') = '1 0' ]]
# Older backups keep the page in cPanel. A choice made in WHM wins.
sleep 1;test "$(icon alice)" = 1
sed -i 's/^FEATURE-THEBACKUP=1/FEATURE-THEBACKUP=0/' /var/cpanel/users/bob
stop;start;sleep 1
test "$(icon bob)" = 0
# Back on: the old backups stay and so does the account's own retention.
ctl "$(on alice "${nightly/\"Daily\":7/\"Daily\":0}")" >/dev/null
finish alice
test "$(ctl '{"Action":"status","Account":"alice"}'|field 'scalar(@{$d->{State}{Points}})."|".$d->{State}{Retention}{Daily}')" = '2|7'
echo 'PASS: switching off keeps the backups and switching on continues with them'
# New accounts stay off until the administrator says otherwise.
account dora "$(date +%s)"
stop;start;sleep 1
test ! -e /etc/thebackup/dora.json
refuse 'changed' "{\"Action\":\"newAccountsOn\",${nightly/$approval/$(printf %064d 0)}}"
sleep 1
ctl "{\"Action\":\"newAccountsOn\",$nightly}" >/dev/null
account erin "$(($(date +%s)+1))"
stop;start
for i in $(seq 100);do if test -e /etc/thebackup/erin.json;then break;fi;sleep .1;done
finish erin
test ! -e /etc/thebackup/dora.json
test ! -e /etc/thebackup/carol.json
test "$(choices|field '$d->{Choices}{New}{Schedule}')" = 04:00
ctl '{"Action":"newAccountsOff"}' >/dev/null
account finn "$(($(date +%s)+1))"
stop;start;sleep 1
test ! -e /etc/thebackup/finn.json
test -z "$(choices|field '$d->{Choices}{New}')"
# An account that goes off before its first backup loses the icon again.
touch /tmp/slow-carol
ctl "$(on carol)" >/dev/null
shows carol 1
ctl '{"Action":"switchOff","Account":"carol"}' >/dev/null
rm /tmp/slow-carol
shows carol ''
test "$(grep -c . /tmp/icon-log)" -le 6
! grep -q 'parked\|dora\|finn' /tmp/icon-log
echo 'PASS: later accounts follow the choice of the administrator'
# The disk fills up while an account is switched on. The storage place is ready,
# but its settings cannot be saved. The next attempt has to work.
cat >/usr/local/thebackup/restic.full <<'SCRIPT'
#!/bin/bash
/restic "$@"
code=$?
if [[ $1 = init && -e /tmp/full ]];then
 rm /tmp/full
 # The first schedule and backup are on the disk before the settings are.
 grep -l '"Schedule":"04:00"' /var/lib/thebackup/*/state.json|xargs grep -l '"State":"Queued"' >/tmp/first||:
 mv /etc/thebackup /etc/thebackup.away
 : >/etc/thebackup
fi
exit $code
SCRIPT
chmod 755 /usr/local/thebackup/restic.full
mv /usr/local/thebackup/restic.full /usr/local/thebackup/restic
account gina 123
touch /tmp/full
if ctl "$(on gina)" >/tmp/out 2>&1;then exit 1;fi
rm /etc/thebackup;mv /etc/thebackup.away /etc/thebackup
test ! -e /etc/thebackup/gina.json
test "$(wc -l </tmp/first)" = 1
test ! -e "$(cat /tmp/first)"
[[ $(row gina) = 'gina.example.test||||||' ]]
ctl "$(on gina)" >/dev/null
finish gina
test "$(ctl '{"Action":"status","Account":"gina"}'|field 'join "|",$d->{State}{Schedule},$d->{State}{Retention}{Daily},$d->{State}{MailRecovery}?1:0')" = '04:00|7|1'
echo 'PASS: a failed attempt leaves nothing behind that stops the next one'
# The rule for new accounts is taken back while it switches several of them on.
cat >/usr/local/thebackup/restic.slow <<'SCRIPT'
#!/bin/bash
if [[ $1 = init ]];then
 touch /tmp/making
 while test -e /tmp/slow-init;do sleep .1;done
fi
exec /restic "$@"
SCRIPT
chmod 755 /usr/local/thebackup/restic.slow
mv /usr/local/thebackup/restic.slow /usr/local/thebackup/restic
ctl "{\"Action\":\"newAccountsOn\",$nightly}" >/dev/null
account hana "$(($(date +%s)+1))";account ivan "$(($(date +%s)+1))"
touch /tmp/slow-init
stop;start
for i in $(seq 200);do if test -e /tmp/making;then break;fi;sleep .1;done
test -e /tmp/making
ctl '{"Action":"newAccountsOff"}' >/dev/null
rm /tmp/making /tmp/slow-init
for i in $(seq 200);do if test -e /etc/thebackup/hana.json;then break;fi;sleep .1;done
finish hana
test ! -e /tmp/making;test ! -e /etc/thebackup/ivan.json
echo 'PASS: no more accounts follow a rule that was taken back'
