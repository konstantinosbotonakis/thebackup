#!/bin/bash
# Add an SFTP save location through the service, against a real SSH server.
set -euo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users /run/sshd
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
adduser -D alice
printf 'USER=alice\nSTARTDATE=123\nOWNER=root\n' >/var/cpanel/users/alice
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
mkdir -p "${!#}/cpmove-alice/homedir/site"
echo original >"${!#}/cpmove-alice/homedir/site/file.txt"
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct
# A storage account with a password. Its login must not stay on this host.
secret=$(head -c 18 /dev/urandom|base64|tr '+/' 'xy')
adduser -D box
# ssh treats loopback addresses in a special way, so the server has another one.
ip addr add 10.9.9.9/32 dev lo
echo '10.9.9.9 box.test' >>/etc/hosts
echo "box:$secret"|chpasswd 2>/dev/null
host(){
 rm -f /tmp/hostkey*
 ssh-keygen -q -t ed25519 -N '' -f /tmp/hostkey
 /usr/sbin/sshd -h /tmp/hostkey -p 2223 -o ListenAddress=10.9.9.9 -o PidFile=/tmp/sshd.pid -o PasswordAuthentication=yes -o PerSourcePenalties=no
 for i in $(seq 50);do if test -s /tmp/sshd.pid;then break;fi;sleep .1;done
}
host
# The address once belonged to another server, and root still knows its key.
# AlmaLinux 8 compares the address too, newer versions of ssh do not.
mkdir -p -m 700 /root/.ssh
ssh-keygen -q -t ed25519 -N '' -f /tmp/former
printf '[10.9.9.9]:2223 %s\n' "$(cut -d' ' -f1,2 /tmp/former.pub)" >/root/.ssh/known_hosts
echo 'CheckHostIP yes' >/root/.ssh/config
chmod 600 /root/.ssh/config /root/.ssh/known_hosts
thebackup enrol alice /var/lib/thebackup/repositories/alice >/dev/null
start(){
 rm -f /run/thebackup/panel.sock
 thebackup serve --pilot alice 2>>/tmp/service.log &
 pid=$!
 for i in $(seq 100);do if test -S /run/thebackup/panel.sock;then break;fi;sleep .1;done
}
start
trap 'code=$?;kill "$pid" 2>/dev/null||:;if test "$code" != 0;then tail -n 8 /tmp/service.log;fi' EXIT
ctl(){ printf '%s' "$2"|su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl' >/tmp/reply||{ cat /tmp/reply >&2;return 1; };cat /tmp/reply; }
refuse(){ if ctl "$2" "$3" >/tmp/out 2>&1;then echo "unexpected success ${BASH_LINENO[0]}";exit 1;fi;grep -q "$1" /tmp/out||{ cat /tmp/out;exit 1; }; }
field(){ perl -MJSON::PP -0777 -ne "my \$d=decode_json(\$_);my \$v=$1;print \$v"; }
at='"Type":"sftp","Host":"box.test","Port":2223,"User":"box","Folder":"backups/thebackup"'
found=$(ctl root "{\"Action\":\"probeLocation\",\"Location\":{\"Name\":\"storagebox\",$at}}")
print=$(printf %s "$found"|field '$d->{LocationCheck}{Fingerprint}')
if printf %s "$found"|grep -q Provider;then exit 1;fi
test "$print" = "$(ssh-keygen -lf /tmp/hostkey.pub|cut -d' ' -f2)"
save(){ printf '{"Action":"saveLocation","Location":{"Name":"storagebox",%s,"Fingerprint":"%s","Password":"%s"}}' "$at" "$1" "$2"; }
refuse . alice "$(save "$print" "$secret")"
refuse 'identity has changed' root "$(save SHA256:wrong "$secret")"
refuse 'refused the login' root "$(save "$print" wrong)"
refuse 'refused the login' root "$(save "$print" '')"
test ! -e /home/box/.ssh/authorized_keys
test ! -e /etc/thebackup/destinations
ctl root "$(save "$print" "$secret")" >/dev/null
test "$(grep -c thebackup /home/box/.ssh/authorized_keys)" = 1
test -d /home/box/backups/thebackup && test -z "$(ls -A /home/box/backups/thebackup)"
test "$(stat -c '%u:%a' /etc/thebackup/sftp-key)" = 0:600
if grep -rqF "$secret" /etc/thebackup /var/lib/thebackup /tmp/service.log;then echo 'password was stored';exit 1;fi
refuse 'already exists' root "$(save "$print" "$secret")"
echo 'PASS: identity confirmed first, wrong logins refused, key installed once and password not stored'
finish(){
 for i in $(seq 240);do
  now=$(ctl root '{"Action":"status","Account":"alice"}'|field '$d->{State}{Jobs}[0]{State}')
  if [[ $now = Completed ]];then return;fi
  [[ $now = Queued || $now = Running ]]||{ echo "job $now";tail -n 5 /tmp/service.log;exit 1; }
  sleep .2
 done
 exit 1
}
stamp(){ ctl root '{"Action":"storage","Account":"alice"}'|field '(grep {$_->{Name} eq "storagebox"} @{$d->{Storage}{Profiles}})[0]->{Version}'; }
ctl root "$(printf '{"Action":"attachStorage","Account":"alice","Destination":"storagebox","Target":"offsite","Approval":"%s"}' "$(stamp)")" >/dev/null
# A time of today that has passed starts a backup at once. So use a place where
# it is about one in the morning.
west=$((10#$(date -u +%H)-1))
if ((west>12));then west=$((west-24));fi
ctl root "$(printf '{"Action":"policy","Account":"alice","Schedule":"03:15","Calendar":{"Zone":"Etc/GMT%+d"},"Retention":{"Last":2,"Daily":7},"OnDemand":true}' "$west")" >/dev/null
# A restart must accept the settings an administrator just saved.
kill "$pid";wait "$pid"||:
start
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
finish
ctl root '{"Action":"checkStorage","Account":"alice","Target":"offsite"}'|field '$d->{StorageCheck}{Points}'|grep -qx 1
ctl root '{"Action":"storage","Account":"alice"}'|grep -q '"Address":"sftp://box@box.test:2223/backups/thebackup/alice-'
ctl root "$(printf '{"Action":"storageCapacity","Destination":"storagebox","Approval":"%s"}' "$(stamp)")"|field '$d->{Capacity}{Total}>0?"yes":"no"'|grep -qx yes
refuse 'in use' root "$(printf '{"Action":"removeLocation","Destination":"storagebox","Approval":"%s"}' "$(stamp)")"
state=$(ctl root '{"Action":"status","Account":"alice"}')
printf %s "$state"|field '$d->{Protection}{Next}=~/T'"$(printf %02d $(((27+west)%24)))"':15:00Z$|T03:15:00/?1:0'|grep -qx 1
printf %s "$state"|field '$d->{Protection}{Copies}[0]{Label}eq"offsite"&&$d->{Protection}{Copies}[0]{Time}&&!$d->{Protection}{Copies}[0]{Behind}&&!$d->{State}{Copied}?1:0'|grep -qx 1
ctl alice '{"Action":"status","Account":"alice"}'|field '$d->{Protection}{Copies}[0]{Time}&&!exists $d->{Protection}{Copies}[0]{Label}&&!exists $d->{Protection}{Copies}[0]{Kind}?1:0'|grep -qx 1
echo 'PASS: schedule and retention survive a restart, backup copied to the SFTP location and verified'
# Backups open without any key until the administrator chooses encryption.
main=/var/lib/thebackup/repositories/alice far=$(ls -d /home/box/backups/thebackup/alice-*)
opens(){ RESTIC_CACHE_DIR=/tmp/cache restic -r "$1" --insecure-no-password --no-lock snapshots --json 2>/dev/null|grep -q '"id"'; }
label(){ ctl root '{"Action":"storage","Account":"alice"}'|field '(grep {$_->{Label} eq "'"$1"'"} @{$d->{Storage}{Repositories}})[0]->{Open}?"open":"encrypted"'; }
change(){ printf '{"Action":"encryptStorage","Account":"alice","Target":"%s","Encrypted":%s}' "$1" "$2"; }
both(){ test "$(label "$1")" = "$3";if [[ $3 = open ]];then opens "$2";else if opens "$2";then exit 1;fi;fi; }
both '' "$main" open;both offsite "$far" open
restic -r "$far" --insecure-no-password --no-lock --no-cache restore latest --target /tmp/elsewhere >/dev/null
find /tmp/elsewhere -name file.txt -exec cat {} +|grep -qx original
refuse . alice "$(change offsite true)"
ctl root "$(change offsite true)" >/dev/null
both offsite "$far" encrypted;both '' "$main" open
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
finish
ctl root '{"Action":"checkStorage","Account":"alice","Target":"offsite"}'|field '$d->{StorageCheck}{Points}'|grep -qx 2
# A change that fails half way must never call an open repository encrypted.
keys(){ chown "$1" "$far/keys";chmod "$2" "$far/keys"; }
keys root 755
if ctl root "$(change offsite false)" >/dev/null 2>&1;then exit 1;fi
both offsite "$far" encrypted
keys box 700
ctl root "$(change offsite false)" >/dev/null
both offsite "$far" open
keys root 755
if ctl root "$(change offsite true)" >/dev/null 2>&1;then exit 1;fi
both offsite "$far" open
keys box 700
ctl root "$(change offsite true)" >/dev/null
ctl root "$(change '' true)" >/dev/null
kill "$pid";wait "$pid"||:
start
both offsite "$far" encrypted;both '' "$main" encrypted
echo 'PASS: backups open without a key by default, encryption can be switched and an interrupted change stays honest'
kill "$(cat /tmp/sshd.pid)";sleep .3;rm -f /tmp/sshd.pid
host
refuse . root '{"Action":"checkStorage","Account":"alice","Target":"offsite"}'
echo 'PASS: changed server identity refused'
folder(){ printf '{"Action":"saveLocation","Location":{"Name":"disk","Type":"local","Path":"%s"}}' "$1"; }
for p in /home/alice/backups /etc/thebackup/x /proc/x relative / /srv/../etc;do refuse 'owned by root' root "$(folder "$p")";done
refuse "inside another save location" root "$(folder /var/lib/thebackup/repositories/x)"
ctl root "$(folder /srv/second/disk)" >/dev/null
test "$(stat -c '%u:%a' /srv/second/disk)" = 0:700
disk=$(ctl root '{"Action":"storage"}'|field '(grep {$_->{Name} eq "disk"} @{$d->{Storage}{Profiles}})[0]->{Version}')
ctl root "$(printf '{"Action":"removeLocation","Destination":"disk","Approval":"%s"}' "$disk")" >/dev/null
test -d /srv/second/disk
if grep -q disk /etc/thebackup/destinations;then exit 1;fi
echo 'PASS: local folders checked for ownership, unused location forgotten with its files kept'
# The page fills in the region of a bucket when its keys are replaced, and
# never gets the keys.
perl -MJSON::PP -0777 -i -pe 'my $d=decode_json($_);$d->{bucket}="s3:https://s3.example.test/shop";$_=encode_json($d)' /etc/thebackup/destinations
(umask 077;echo '{"bucket":{"AccessKey":"access-1","SecretKey":"secret-1","Region":"eu-central-1"}}' >/etc/thebackup/storage-credentials)
seen=$(ctl root '{"Action":"storage"}')
test "$(printf %s "$seen"|field '(grep {$_->{Name} eq "bucket"} @{$d->{Storage}{Profiles}})[0]->{Region}')" = eu-central-1
if printf %s "$seen"|grep -q 'access-1\|secret-1';then exit 1;fi
echo 'PASS: the region of a bucket is shown and its keys are not'
