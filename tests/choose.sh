#!/bin/bash
# Every cPanel account starts without backups. The administrator switches
# accounts on and off, and decides what happens with accounts created later.
set -Eeuo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
mkdir -p /usr/local/thebackup /usr/local/cpanel/{scripts,bin} /run/thebackup /var/cpanel/{users,suspended}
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
nightly="\"Destination\":\"local\",\"Approval\":\"$approval\",\"Schedule\":\"04:00\",\"Calendar\":{\"Zone\":\"Europe/Athens\"},\"Retention\":{\"Last\":2,\"Daily\":7}"
on(){ printf '{"Action":"switchOn","Account":"%s",%s}' "$1" "${2:-$nightly}"; }
# Customers can neither look nor change anything.
for op in accountChoices switchOn switchOff newAccountsOn newAccountsOff;do
 if printf '{"Action":"%s","Account":"alice"}' "$op"|su -s /bin/sh alice -c 'thebackup ctl' >/dev/null 2>&1;then exit 1;fi
done
refuse 'invalid request' "$(on alice "${nightly/04:00/4:00}")"
refuse 'changed' "$(on alice "${nightly/$approval/$(printf %064d 0)}")"
test ! -e /etc/thebackup/alice.json
refuse 'denied' "$(on parked)"
# Two accounts start. The other two stay untouched.
ctl "$(on alice)" >/dev/null
ctl "$(on bob)" >/dev/null
refuse 'already on' "$(on alice)"
finish alice;finish bob
[[ $(row alice) = 'alice.example.test|2097152|1|'*'|'*'||' && $(row alice) != *'|||||' ]]
test "$(sort /tmp/captures|tr '\n' ' ')" = 'alice bob '
test "$(ls /etc/thebackup/*.json|wc -l)" = 2
test "$(ctl '{"Action":"list"}'|field '$d->{Others}')" = 2
test "$(ctl '{"Action":"status","Account":"alice"}'|field 'join "|",$d->{State}{Schedule},$d->{State}{Calendar}{Zone},$d->{State}{Retention}{Daily}')" = '04:00|Europe/Athens|7'
# These backups open without a key, because nobody asked for encryption.
RESTIC_CACHE_DIR=/tmp/c restic -r /var/lib/thebackup/repositories/alice --insecure-no-password snapshots >/dev/null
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
echo 'PASS: later accounts follow the choice of the administrator'
