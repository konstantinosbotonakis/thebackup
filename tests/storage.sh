#!/bin/bash
# Synthetic cPanel identities. All remote endpoints are inside the same
# disposable Linux container, with no external networking or host secrets.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
test ! -e /root/.ssh
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users /srv/primary /srv/secondary
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab /root/.ssh
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\nPLAN=shop\nDNS=%s.test\n' "$u" >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
user=${@: -2:1}
dest="${!#}/cpmove-$user"
mkdir -p "$dest/homedir"
echo "$user" >>/lab/captures
echo "$user data" >"$dest/homedir/account"
SCRIPT
chmod +x /usr/local/cpanel/scripts/pkgacct
umask 077
cd /lab
ssh-keygen -q -t ed25519 -N '' -f /root/.ssh/id_ed25519
cp /root/.ssh/id_ed25519.pub /root/.ssh/authorized_keys
ssh-keygen -q -t ed25519 -N '' -f /lab/hostkey
printf '127.0.0.1 ' > /root/.ssh/known_hosts
cat /lab/hostkey.pub >> /root/.ssh/known_hosts
cat >/root/.ssh/config <<'SSH'
Host lab
 HostName 127.0.0.1
 BatchMode yes
 StrictHostKeyChecking yes
 User root
SSH
/usr/sbin/sshd -h /lab/hostkey -o ListenAddress=127.0.0.1 -o PasswordAuthentication=no -o PermitRootLogin=prohibit-password
printf '%s\n' '{"primary":"/srv/primary","archive":"/srv/secondary","ssh":"sftp:lab:/srv/ssh","cloud":"s3:http://127.0.0.1:19000/thebackup/hosts"}' >/etc/thebackup/destinations
trap 'if [[ -n ${pid:-} ]];then stop;fi;if [[ -n ${server:-} ]];then kill "$server";wait "$server" || test $? = 143;fi' EXIT
if test -x /rclone;then
 mkdir -p /srv/cloud/thebackup
 secret=$(head -c 36 /dev/urandom | base64 | tr / _)
 printf 'AWS_ACCESS_KEY_ID=labuser\nAWS_SECRET_ACCESS_KEY=%s\n' "$secret" >/etc/thebackup/alice.env
 RCLONE_AUTH_KEY="\"labuser,$secret\"" /rclone serve s3 /srv/cloud --addr 127.0.0.1:19000 >/lab/protocol.log 2>&1 &
 server=$!
 for i in $(seq 100);do if (echo >/dev/tcp/127.0.0.1/19000) 2>/dev/null;then break;fi;sleep .1;done
 kill -0 "$server"
fi
thebackup enrol alice /srv/primary/alice --reseller
ctl(){ printf '%s' "$2"|su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at line ${BASH_LINENO[0]}";exit 1;fi; }
start(){
 thebackup serve 2>>/lab/service.log &
 pid=$!
 for i in $(seq 100);do if ctl root '{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
storage(){ ctl root '{"Action":"storage"}'; }
version(){
 storage|LABEL=$1 perl -MJSON::PP -0777 -ne 'my ($p)=grep {$_->{Name} eq $ENV{LABEL}} @{decode_json($_)->{Storage}{Profiles}};die unless length($p->{Version})==64;print $p->{Version}'
}
policy(){
 local label=$1 base=$2 mode=$3 limit=$4 connections=$5 existing=${6:-$1}
 printf '{"Action":"saveStorage","Approval":"%s","Profile":{"Name":"%s","Root":"%s","Mode":"%s","DiskLimit":%d,"Connections":%d}}' "$(version "$existing")" "$label" "$base" "$mode" "$limit" "$connections"
}
remove(){
 ctl root "$(printf '{"Action":"removeStorage","Approval":"%s","Profile":{"Name":"%s"}}' "$(version "$1")" "$1")"
}
attach(){
 ctl root "$(printf '{"Action":"attachStorage","Account":"alice","Destination":"%s","Target":"%s","Approval":"%s"}' "$1" "$2" "$(version "$1")")"
}
inspect(){
 ctl root "$(printf '{"Action":"checkStorage","Account":"alice","Target":"%s"}' "$1")"
}
run(){
 local account=${3:-alice}
 ctl root "$(printf '{"Action":"%s","Account":"%s"}' "$1" "$account")" >/dev/null
 for n in $(seq 400);do
  status=$(ctl root "$(printf '{"Action":"status","Account":"%s"}' "$account")")
  current=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == ${2:-Completed} ]];then return;fi
  if [[ $current != Queued && $current != Running ]];then echo "got $current instead of ${2:-Completed}";tail -5 /lab/service.log;exit 1;fi
  sleep .25
 done
 exit 1
}
start
# Browser fixture ready
if [[ ${1:-} = capacity ]];then source /tests/storage-capacity.sh;exit;fi
admin=$(storage)
[[ $admin == *primary* && $admin == *'"Address":"/srv/primary/alice"'* && $admin == *'"Address":"sftp:lab:/srv/ssh"'* ]]
# Addresses are for the root administrator. Customers and resellers see the type.
for u in alice partner;do
 seen="$(ctl "$u" '{"Action":"list"}')$(ctl "$u" '{"Action":"status","Account":"alice"}')"
 [[ $seen == *alice* && $seen != *'/srv/'* && $seen != *'127.0.0.1'* && $seen != *'lab:'* && $seen != *'"Address"'* ]]
done
for u in alice bob partner;do
 for action in storage saveStorage removeStorage checkStorage attachStorage;do
 deny ctl "$u" "$(printf '{"Action":"%s","Account":"alice"}' "$action")"
 done
done
deny ctl root '{"Action":"saveStorage","Profile":{"Name":"evil","Root":"/tmp/path","Mode":"active"}}'
deny ctl root "$(policy bad cloud active 10 2 cloud)"
deny ctl root "$(policy bob archive invalid 0 2 archive)"
deny ctl root "$(policy mirror archive active 0 65 archive)"
deny ctl root "$(policy '../escape' archive active 0 1 archive)"
create=$(policy mirror archive active 85 2 archive)
ctl root "$create" >/dev/null
deny ctl root "$create"
old=$(policy mirror archive active 90 2)
ctl root "$(policy mirror archive active 98 3)" >/dev/null
deny ctl root "$old"
ctl root "$(policy spare archive active 0 0 archive)" >/dev/null
remove spare >/dev/null
[[ $(storage) != *spare* ]]
echo 'PASS: root-only profiles, version conflicts, limits and no addresses for customers or resellers'
inspect ''|grep -q '"Pinned":true'
run backup
first=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
before=$(find /srv/primary -type f |sort|xargs sha256sum)
report=$(inspect '')
[[ $report == *'"Points":1'* && $report == *'"Pinned":true'* ]]
test "$before" = "$(find /srv/primary -type f |sort|xargs sha256sum)"
ctl root "$(policy primary '' readonly 0 1)" >/dev/null
deny ctl root '{"Action":"enrol","Account":"bob","Destination":"primary"}'
run backup Failed
[[ $status == *'read-only'* ]]
test "$(wc -l </lab/captures)" = 1
copy=$(thebackup recover alice "$first")
test "$(cat "$copy/homedir/account")" = 'alice data'
test "$before" = "$(find /srv/primary -type f |sort|xargs sha256sum)"
ctl root "$(policy primary '' disabled 0 1)" >/dev/null
deny inspect ''
deny thebackup points alice
ctl root "$(policy primary '' active 1 1)" >/dev/null
if storage|perl -MJSON::PP -0777 -ne 'my ($p)=grep {$_->{Name} eq "primary"} @{decode_json($_)->{Storage}{Profiles}};my $u=$p->{Usage};exit($u->{Available}<0.99*$u->{Total}?0:1)';then
 run backup Failed
 [[ $status == *'disk limit'* ]]
 test "$(wc -l </lab/captures)" = 1
 echo 'PASS: current local volume threshold blocked packaging before the source was read'
fi
ctl root "$(policy primary '' active 0 3)" >/dev/null
echo 'PASS: unlock-free inspection, read-only restore, disabled access and unchanged repository data'
# A refused change must leave the page with the truth about the encryption.
encryption(){ printf '{"Action":"encryptStorage","Account":"alice","Encrypted":%s}' "$1"; }
opened(){ storage|perl -MJSON::PP -0777 -ne 'my ($r)=grep {!$_->{Label}} @{decode_json($_)->{Storage}{Repositories}};print $r->{Open}?"open":"encrypted"'; }
ctl root "$(encryption true)" >/dev/null
test "$(opened)" = encrypted
ctl root "$(policy primary '' readonly 0 3)" >/dev/null
if ctl root "$(encryption false)" >/lab/response 2>&1;then exit 1;fi
grep -q 'read-only' /lab/response
test "$(opened)" = encrypted
ctl root "$(policy primary '' active 0 3)" >/dev/null
ctl root "$(encryption false)" >/dev/null
test "$(opened)" = open
echo 'PASS: read-only storage refuses a change of the encryption and still shows the right state'
attach mirror second >/dev/null
deny attach mirror duplicate
deny remove mirror
deny remove archive
inspect second|grep -q '"Points":0'
run sync
inspect second|grep -q '"Points":1'
test "$(find /srv/secondary -name config|wc -l)" = 1
ctl root "$(policy archive '' readonly 0 0)" >/dev/null
deny ctl root '{"Action":"enrol","Account":"bob","Destination":"mirror"}'
run backup Partial
inspect second|grep -q '"Points":1'
test "$(thebackup points alice|perl -MJSON::PP -0777 -ne 'print scalar @{decode_json($_)}')" = 2
ctl root "$(policy archive '' active 0 0)" >/dev/null
run sync
inspect second|grep -q '"Points":2'
echo 'PASS: live secondary attachment, parent restriction, primary preserved on failure and resynchronisation'
# Two failed backups from an earlier version, one of them from today, and one of another host.
keyid=$(perl -MJSON::PP -0777 -ne 'print decode_json($_)->{ID}' /etc/thebackup/alice.json)
engine(){ RESTIC_PASSWORD_FILE="/etc/thebackup/$keyid.key" RESTIC_REPOSITORY=/srv/primary/alice restic "$@"; }
saved(){ engine snapshots --json --no-lock|perl -MJSON::PP -0777 -ne 'print join " ",sort map {$_->{id}} @{decode_json($_)}'; }
published=$(saved)
echo 'half a backup' >/lab/left
before_yesterday=$(perl -MPOSIX=strftime -e 'print strftime("%Y-%m-%d %H:%M:%S",gmtime(time-2*86400))')
(cd /lab;engine backup --quiet --host "$keyid" --tag account left)
(cd /lab;engine backup --quiet --host "$(printf 'a%.0s' {1..64})" --tag account --time "$before_yesterday" left)
kept=$(saved)
(cd /lab;engine backup --quiet --host "$keyid" --tag account --time "$before_yesterday" left)
all=$(saved)
test "$(wc -w <<<"$published $kept $all")" = 11
mirror=$(find /srv/secondary -type f ! -path '*/locks/*'|sort|xargs sha256sum)
ctl root "$(policy primary '' readonly 0 1)" >/dev/null
run compact Failed
test "$(saved)" = "$all"
ctl root "$(policy primary '' active 0 3)" >/dev/null
deny ctl alice '{"Action":"compact","Account":"alice"}'
deny ctl partner '{"Action":"compact","Account":"alice"}'
run compact
test "$(saved)" = "$kept"
test "$(thebackup points alice|perl -MJSON::PP -0777 -ne 'print join " ",sort map {$_->{ID}} @{decode_json($_)}')" = "$published"
test "$mirror" = "$(find /srv/secondary -type f ! -path '*/locks/*'|sort|xargs sha256sum)"
grep -q 'alice: removed leftovers of failed backups: 1$' /lab/service.log
# A second copy that an administrator closed for changes does not stop the cleanup.
ctl root "$(policy archive '' readonly 0 0)" >/dev/null
run compact
run check
test "$mirror" = "$(find /srv/secondary -type f ! -path '*/locks/*'|sort|xargs sha256sum)"
ctl root "$(policy archive '' active 0 0)" >/dev/null
echo 'PASS: freeing up space removed one old failed backup, and kept published, fresh and foreign ones, a read-only place and the second copy'
ctl root "$(policy sftpstore ssh active 0 2 ssh)" >/dev/null
attach sftpstore sshcopy >/dev/null
if test -x /rclone;then
 ctl root "$(policy cloudstore cloud active 0 3 cloud)" >/dev/null
 attach cloudstore s3copy >/dev/null
fi
run sync
stop
start
for label in second sshcopy $(if test -x /rclone;then echo s3copy;fi);do
 report=$(inspect "$label")
 [[ $report == *'"Points":2'* && $report == *'"Pinned":true'* ]]
 id=$(thebackup points alice "$label"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{ID}')
 copy=$(thebackup recover alice "$id" "$label")
 test "$(cat "$copy/homedir/account")" = 'alice data'
 echo "PASS: independently encrypted recovery through $label after restart"
done
storage >/lab/response
if test -n "${secret:-}" && grep -qF "$secret" /lab/response /lab/service.log;then exit 1;fi
if grep -q 'AWS_' /lab/response;then exit 1;fi
# Remove only the synthetic primary from reach and serve from a read-only mirror.
mv /srv/primary/alice /srv/primary/original
ctl root "$(policy mirror archive readonly 98 3)" >/dev/null
points='{"Action":"copyPoints","Account":"alice","Target":"second"}'
deny ctl alice "$points"
deny ctl partner "$points"
deny ctl root '{"Action":"copyPoints","Account":"alice","Target":"../other"}'
locks=$(stat -c '%y' /srv/secondary/thebackup-mirror/*/locks)
copyID=$(ctl root "$points"|perl -MJSON::PP -0777 -ne 'my $a=decode_json($_)->{CopyPoints};die unless @$a==2;print $a->[0]{ID}')
request=$(printf '{"Action":"downloadArchive","Account":"alice","Target":"second","ID":"%s","Format":"tar.gz"}' "$copyID")
deny ctl alice "$request"
deny ctl partner "${request/\"Target\":/\"Path\":\"homedir\",\"Target\":}"
ctl root "$request" >/dev/null
for i in $(seq 200);do
 status=$(ctl root '{"Action":"status","Account":"alice"}')
 state=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
 if [[ $state == Completed ]];then break;fi
 [[ $state == Queued || $state == Running ]]
 sleep .25
done
fetch=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'my $j=decode_json($_)->{State}{Jobs}[0];die unless $j->{Result} eq "cpmove-alice.tar.gz";print encode_json({Action=>"fetch",Account=>"alice",ID=>$j->{ID}})')
deny ctl alice "$fetch"
deny ctl partner "$fetch"
ctl root "$fetch" >/lab/recovered.tar.gz
test "$(tar -xOzf /lab/recovered.tar.gz cpmove-alice/homedir/account)" = "alice data"
test ! -e /srv/primary/alice
test "$(stat -c '%y' /srv/secondary/thebackup-mirror/*/locks)" = "$locks"
[[ $(ctl partner '{"Action":"status","Account":"alice"}') != *"$copyID"* ]]
echo 'PASS: administrator recovered from a read-only mirror, with no lock writes, no primary and no customer access'
# A different, readable repository created with the same lab key must fail identity checks.
keyid=$(perl -MJSON::PP -0777 -ne 'print decode_json($_)->{ID}' /etc/thebackup/alice.json)
RESTIC_PASSWORD_FILE="/etc/thebackup/$keyid.key" RESTIC_REPOSITORY=/srv/primary/alice restic init >/dev/null
deny inspect ''
deny thebackup points alice
run backup Failed
[[ $status == *'identity does not match'* ]]
test "$(wc -l </lab/captures)" = 2
echo 'PASS: a replacement repository with the same password was rejected before packaging'
if test -x /rclone;then
 # The engine takes one pair of S3 keys for both ends of a copy.
 mkdir -p /srv/other/thebackup
 other=$(head -c 36 /dev/urandom|base64|tr / _)
 RCLONE_AUTH_KEY="\"second,$other\"" /rclone serve s3 /srv/other --addr 127.0.0.1:19001 >/lab/other.log 2>&1 &
 trap 'kill "$!";if [[ -n ${pid:-} ]];then stop;fi;kill "$server"' EXIT
 for i in $(seq 100);do if (echo >/dev/tcp/127.0.0.1/19001) 2>/dev/null;then break;fi;sleep .1;done
 printf '%s\n' '{"cloud":"s3:http://127.0.0.1:19000/thebackup/hosts","twin":"s3:http://127.0.0.1:19000/thebackup/twin","other":"s3:http://127.0.0.1:19001/thebackup/hosts"}' >/etc/thebackup/destinations
 pair='{"AccessKey":"%s","SecretKey":"%s","Region":"us-east-1"}'
 printf '{"cloud":'"$pair"',"twin":'"$pair"',"other":'"$pair"'}\n' labuser "$secret" labuser "$secret" second "$other" >/etc/thebackup/storage-credentials
 ctl root '{"Action":"enrol","Account":"bob","Destination":"cloud"}' >/dev/null
 copy_to(){ ctl root "$(printf '{"Action":"attachStorage","Account":"bob","Destination":"%s","Target":"%s","Approval":"%s"}' "$1" "$1" "$(version "$1")")"; }
 if copy_to other >/lab/response 2>&1;then exit 1;fi
 grep -q 'different access keys' /lab/response
 test -z "$(find /srv/other -type f)"
 copy_to twin >/dev/null
 run backup Completed bob
 echo 'PASS: a copy between two S3 places with different keys is refused with the reason'
fi
