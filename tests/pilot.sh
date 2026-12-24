#!/bin/bash
# Pilot with two named accounts and two other Linux identities outside it.
set -euo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in pilot second bystander partner;do
 adduser -D "$u"
 printf 'USER=%s\nSTARTDATE=123\nOWNER=root\n' "$u" >/var/cpanel/users/"$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
case "$2" in pilot|second);;*)exit 1;;esac
mkdir -p "$3/cpmove-$2/homedir/site"
echo "original $2" >"$3/cpmove-$2/homedir/site/file.txt"
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct
thebackup enrol pilot /var/lib/thebackup/repositories/pilot
thebackup enrol second /var/lib/thebackup/repositories/second
# The named accounts must match the enrolled ones exactly.
for names in pilot 'pilot root' 'pilot bystander' 'pilot second partner';do
 if timeout 10 thebackup serve --pilot $names 2>/dev/null;then exit 1;else test $? -ne 124;fi
done
thebackup serve --pilot pilot second &
pid=$!
trap 'kill "$pid";wait "$pid"' EXIT
ctl(){ printf '%s' "$2"|su -s /bin/sh "$1" -c /usr/local/thebackup/thebackup\ ctl; }
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success ${BASH_LINENO[0]}";exit 1;fi; }
for i in $(seq 100);do if test -S /run/thebackup/panel.sock;then break;fi;sleep .1;done
listed(){ ctl "$1" '{"Action":"list"}'|perl -MJSON::PP -0777 -ne 'my $a=decode_json($_)->{Accounts};die if grep {!$_->{Pilot}} @$a;print join " ",sort map {$_->{Name}} @$a'; }
test "$(listed root)" = 'pilot second'
test "$(listed second)" = second
deny ctl pilot '{"Action":"status","Account":"second"}'
deny ctl pilot '{"Action":"backup","Account":"second"}'
deny ctl second '{"Action":"browse","Account":"pilot","ID":"latest"}'
for u in root pilot;do
 test "$u" = root || test "$(listed "$u")" = pilot
 for op in enrol discover saveGroup savePlan saveOrphan;do
  deny ctl "$u" "$(printf '{"Account":"pilot","Action":"%s"}' "$op")"
 done
 deny ctl "$u" '{"Action":"backup","Account":"bystander"}'
done
# Only the administrator reaches settings and storage in the pilot.
for op in policy queuePolicy storage attachStorage probeLocation saveLocation removeLocation compact vaultStatus vaultSchedule vaultBackup;do
 deny ctl pilot "$(printf '{"Account":"pilot","Action":"%s"}' "$op")"
done
ctl root '{"Action":"storage","Account":"pilot"}'|grep -q '"Address":"/var/lib/thebackup/repositories/pilot"'
for u in bystander partner;do deny ctl "$u" '{"Action":"list"}';done
ctl root '{"Action":"backup","Account":"pilot"}' >/dev/null
finish(){
 for i in $(seq 180);do
  result=$(ctl pilot '{"Action":"status","Account":"pilot"}')
  current=$(printf %s "$result"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current = Completed ]];then return;fi
  [[ $current = Queued || $current = Running ]]
  sleep .2
 done
 exit 1
}
finish
id=$(printf %s "$result"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
ctl pilot "$(printf '{"Action":"copy","Account":"pilot","Path":"homedir/site/file.txt","ID":"%s"}' "$id")" >/dev/null
finish
grep -qx 'original pilot' /home/pilot/TheBackup-*/file.txt
! ls -d /home/second/TheBackup-* 2>/dev/null
# The vault carries the keys of both accounts and nothing outside the pilot.
umask 077
head -c 48 /dev/urandom|base64 >/root/vault-password
thebackup vault init /root/vault /root/vault-password >/dev/null
thebackup vault schedule /root/vault /root/vault-password off
ctl root '{"Action":"vaultBackup"}' >/dev/null
for i in $(seq 100);do
 state=$(ctl root '{"Action":"vaultStatus"}'|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Vault}{Status}')
 if [[ $state = Completed ]];then break;fi
 [[ $state = Queued || $state = Running ]]
 sleep .2
done
test "$state" = Completed
point=$(thebackup vault points /root/vault /root/vault-password|perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{ID}')
kept=$(thebackup vault recover /root/vault /root/vault-password "$point"|tail -1)
test "$(cd "$kept" && ls *.json|tr '\n' ' ')" = 'pilot.json second.json '
for key in /etc/thebackup/*.key;do cmp "$key" "$kept/${key##*/}";done
sed -i 's/STARTDATE=123/STARTDATE=124/' /var/cpanel/users/pilot
deny ctl pilot '{"Action":"list"}'
deny ctl root '{"Action":"list"}'
deny ctl root '{"Action":"status","Account":"pilot"}'
test "$(listed second)" = second
echo 'PASS: pilot isolation between accounts, real encrypted backup and file restore, keys of both accounts in the vault, changed identity denied'
