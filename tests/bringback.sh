#!/bin/bash
# Lose a server, then bring its accounts back on a fresh one from SFTP storage.
# "return" follows one account through a restart, "refuse" covers the rest.
set -Eeuo pipefail
mode=${1:-return}
case $mode in return)lost=(alice dora);;refuse)lost=(broken carol);;*)exit 1;;esac
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users /var/cpanel/suspended /run/sshd /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /lab/engine
# The engine, and a way to end the service at a certain moment of coming back.
cat >/usr/local/thebackup/restic <<'SCRIPT'
#!/bin/bash
end(){ rm /lab/stop;kill -9 "$(cat /lab/pid)";exit 1; }
case "$(cat /lab/stop 2>/dev/null):$1:$*" in
 before:key:*' add '*) end;;
 after:key:*' add '*) /lab/engine "$@";end;;
 saved:snapshots:*) if test -e /etc/thebackup/alice.json || test -e /etc/thebackup/carol.json;then end;fi;;
esac
exec /lab/engine "$@"
SCRIPT
chmod 700 /usr/local/thebackup/restic /lab/engine
export PATH=/usr/local/thebackup:$PATH
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
name="${@: -2:1}" dest="${!#}/cpmove-${@: -2:1}"
mkdir -p "$dest"/{homedir,mysql,cp}
cp -a "/home/$name/." "$dest/homedir/"
ln -sfn "/etc/apache2/logs/domlogs/$name" "$dest/homedir/access-logs"
cp "/var/cpanel/users/$name" "$dest/cp/$name"
echo "SELECT '$name';" >"$dest/mysql/${name}_shop.sql"
SCRIPT
cat >/usr/local/cpanel/scripts/restorepkg <<'SCRIPT'
#!/bin/bash
set -eu
test "$#" = 2 && test "$1" = --restricted
name=$(basename "$2");name=${name#cpmove-};name=${name%%.*}
test ! -e "/var/cpanel/users/$name" && test ! -e "/home/$name"
echo "$name" >>/lab/calls
work=$(mktemp -d /lab/in.XXXXXX)
tar -xf "$2" -C "$work"
src=$work/cpmove-$name
grep -qx "USER=$name" "$src/cp/$name"
grep -q "$name" "$src/mysql/${name}_shop.sql"
if test "$name" = broken;then exit 1;fi
adduser -D "$name"
cp -R "$src/homedir/." "/home/$name/"
chown -R "$name:$name" "/home/$name"
sed 's/STARTDATE=123/STARTDATE=555/' "$src/cp/$name" >"/var/cpanel/users/$name"
SCRIPT
chmod 755 /usr/local/cpanel/scripts/{pkgacct,restorepkg}
secret=$(head -c 18 /dev/urandom|base64|tr '+/' 'xy')
adduser -D box
echo "box:$secret"|chpasswd 2>/dev/null
ssh-keygen -q -t ed25519 -N '' -f /tmp/hostkey
/usr/sbin/sshd -h /tmp/hostkey -p 2223 -o ListenAddress=127.0.0.1 -o PidFile=/tmp/sshd.pid -o PasswordAuthentication=yes -o PerSourcePenalties=no
fresh(){ rm -rf /etc/thebackup /var/lib/thebackup;mkdir -m 700 /etc/thebackup /var/lib/thebackup; }
start(){
 rm -f /run/thebackup/panel.sock
 thebackup serve 2>>/tmp/service.log &
 pid=$!
 echo $pid >/lab/pid
 for i in $(seq 100);do if test -S /run/thebackup/panel.sock;then break;fi;sleep .1;done
}
stop(){ kill "$pid";wait "$pid"||:; }
# crash MOMENT REQUEST ends the service there and starts it again.
crash(){
 echo "$1" >/lab/stop
 if ctl "$2" >/dev/null 2>&1;then echo 'the service went on';exit 1;fi
 test ! -e /lab/stop
 wait "$pid"||:
 start
}
trap 'echo "failed at line $LINENO: $BASH_COMMAND"' ERR
trap 'code=$?;kill "$pid" 2>/dev/null||:;if test "$code" != 0;then tail -n 8 /tmp/service.log;fi' EXIT
ctl(){ printf '%s' "$1"|thebackup ctl >/tmp/reply||{ cat /tmp/reply >&2;return 1; };cat /tmp/reply; }
refuse(){ if ctl "$2" >/tmp/out 2>&1;then echo "unexpected success ${BASH_LINENO[0]}";exit 1;fi;grep -q "$1" /tmp/out||{ cat /tmp/out;exit 1; }; }
field(){ perl -MJSON::PP -0777 -ne "my \$d=decode_json(\$_);my \$v=$1;print \$v"; }
at='"Type":"sftp","Host":"127.0.0.1","Port":2223,"User":"box","Folder":"thebackup"'
connect(){
 print=$(ctl "{\"Action\":\"probeLocation\",\"Location\":{\"Name\":\"storagebox\",$at}}"|field '$d->{LocationCheck}{Fingerprint}')
 ctl "$(printf '{"Action":"saveLocation","Location":{"Name":"storagebox",%s,"Fingerprint":"%s","Password":"%s"}}' "$at" "$print" "$secret")" >/dev/null
}
finish(){
 for i in $(seq 240);do
  now=$(ctl "{\"Action\":\"status\",\"Account\":\"$1\"}"|field '$d->{State}{Jobs}[0]{State}')
  if [[ $now = Completed ]];then return;fi
  [[ $now = Queued || $now = Running ]]||{ echo "job $now";exit 1; }
  sleep .2
 done
 exit 1
}
# The old server keeps its accounts in the storage box. Carol is encrypted.
fresh
start
connect
stop
for u in "${lost[@]}" bob;do
 adduser -D "$u"
 echo "site of $u" >"/home/$u/index.html";chown "$u:$u" "/home/$u/index.html"
 printf 'USER=%s\nSTARTDATE=123\nOWNER=root\nDNS=%s.example.test\n' "$u" "$u" >"/var/cpanel/users/$u"
 thebackup enrol "$u" "/var/lib/thebackup/repositories/$u" $([[ $u != carol ]]||echo --encrypt) >/dev/null
done
start
stamp=$(ctl '{"Action":"storage"}'|field '(grep {$_->{Name} eq "storagebox"} @{$d->{Storage}{Profiles}})[0]->{Version}')
for u in "${lost[@]}" bob;do
 ctl "$(printf '{"Action":"attachStorage","Account":"%s","Destination":"storagebox","Target":"offsite","Approval":"%s","Encrypted":%s}' "$u" "$stamp" "$([[ $u = carol ]]&&echo true||echo false)")" >/dev/null
 ctl "{\"Action\":\"backup\",\"Account\":\"$u\"}" >/dev/null
done
for u in "${lost[@]}" bob;do finish "$u";done
if [[ $mode = return ]];then
 echo 'second visit' >>/home/alice/index.html
 ctl '{"Action":"backup","Account":"alice"}' >/dev/null;finish alice
 # cPanel renames an account. Its folder in the storage box keeps the old name.
 stop
 sed 's/^USER=.*/USER=dorothy/' /var/cpanel/users/dora >/var/cpanel/users/dorothy;rm /var/cpanel/users/dora
 mv /home/dora /home/dorothy;sed -i 's/^dora:/dorothy:/;s#/home/dora:#/home/dorothy:#' /etc/passwd /etc/group /etc/shadow
 echo 'after the rename' >/home/dorothy/index.html
 start;for i in $(seq 100);do if test -e /etc/thebackup/dorothy.json;then break;fi;sleep .1;done
 ctl '{"Action":"backup","Account":"dorothy"}' >/dev/null;finish dorothy
 lost=(alice dorothy)
else broken=$(perl -MJSON::PP -0777 -ne 'print decode_json($_)->{ID}' /etc/thebackup/broken.json);key=$(cat "/etc/thebackup/$(perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Copies}[0]{KeyID}' /etc/thebackup/carol.json).key");fi
stop
# The server is gone. Bob was already created again by hand on the new one.
for u in "${lost[@]}";do deluser --remove-home "$u" 2>/dev/null;rm "/var/cpanel/users/$u";done
fresh
start
connect
mkdir -p /home/box/thebackup/photos /home/box/thebackup/thebackup-old;chown -R box /home/box/thebackup/{photos,thebackup-old}
found=$(ctl '{"Action":"findAccounts","Destination":"storagebox"}')
test "$(printf %s "$found"|field 'join(" ",map {$_->{Name}.($_->{Present}?"!":"")} @{$d->{Found}})')" = "$([[ $mode = return ]]&&echo 'alice bob! dora'||echo 'bob! broken carol')"
folder(){ printf %s "$found"|field "(grep {\$_->{Name} eq \"$1\"} @{\$d->{Found}})[0]->{Folder}"; }
look(){ printf '{"Action":"readFound","Destination":"storagebox","Path":"%s","Key":"%s"}' "$(folder "$1")" "${2:-}"; }
point(){ ctl "$(look "$1" "${3:-}")"|field "\$d->{Found}[0]{Points}[$2]{ID}"; }
# Four o'clock must not pass during the test, so use a place where it is about noon.
zone=$(printf 'Etc/GMT%+d' $((10#$(date -u +%H)-12)))
back(){ printf '{"Action":"bringBack","Account":"%s","Destination":"storagebox","Path":"%s","ID":"%s","Key":"%s","Schedule":"04:00","Calendar":{"Zone":"%s"}}' "$1" "$(folder "$1")" "$2" "${3:-}" "$zone"; }
active(){ ctl "{\"Action\":\"status\",\"Account\":\"$1\"}"|field '$d->{Recovery}?0:1'; }
wait_for(){ for i in $(seq 240);do if [[ $(active "$1") = 1 ]];then return;fi;sleep .25;done;ctl "{\"Action\":\"status\",\"Account\":\"$1\"}";exit 1; }
if [[ $mode = return ]];then
test "$(ctl "$(look alice)"|field 'scalar @{$d->{Found}[0]{Points}}')" = 2
# The service dies before the storage knows the new key, after that, and when
# the account is saved but not yet in the queue. Each time the same request works.
keys(){ /lab/engine -r "/home/box/thebackup/$(folder alice)" --insecure-no-password --no-lock key list --json|field 'scalar @$d'; }
first=$(keys)
again=$(back alice "$(point alice 0)")
crash before "$again"
own=$(ls /etc/thebackup/*.key)
sum=$(sha256sum "$own")
test ! -e /etc/thebackup/alice.json && test "$(keys)" = "$first"
crash after "$again"
test ! -e /etc/thebackup/alice.json && test "$(keys)" = $((first+1))
crash saved "$again"
test -e /etc/thebackup/alice.json && test "$(sha256sum "$own")" = "$sum" && test "$(keys)" = $((first+1))
test "$(ctl '{"Action":"findAccounts","Destination":"storagebox"}'|field 'join(" ",map {$_->{Name}.($_->{Present}?"!":"")} @{$d->{Found}})')" = 'alice bob! dora'
echo 'PASS: a service that dies in between goes on with the same key'
# A first attempt that stops before cPanel can be repeated from the same window.
exec 8>>/var/lib/thebackup/restorepkg.lock;flock 8
ctl "$(back alice "$(point alice 0)")" >/dev/null
last(){ ctl '{"Action":"status","Account":"alice"}'|field '$d->{Recovery}{LastCreation}{State}'; }
for i in $(seq 200);do if [[ $(last) = Failed ]];then break;fi;sleep .2;done
test "$(last)" = Failed && test ! -e /lab/calls
flock -u 8;exec 8>&-
test "$(ctl '{"Action":"findAccounts","Destination":"storagebox"}'|field 'join(" ",map {$_->{Name}.($_->{Present}?"!":"")} @{$d->{Found}})')" = 'alice bob! dora'
# The older of two dates. Hold the configuration lock, so the restart falls
# between the new hosting account and its activation. This time the window asks
# for another nightly backup, and the last answer counts.
ctl "$(back alice "$(point alice 1)"|sed 's/04:00/05:15/')" >/dev/null
exec 9>>/var/lib/thebackup/enrol.lock;flock 9
for i in $(seq 200);do if [[ $(last) = Review ]];then break;fi;sleep .2;done
test "$(last)" = Review && test -e /var/cpanel/users/alice
test "$(active alice)" = 0
stop
flock -u 9;exec 9>&-
start
wait_for alice
test "$(cat /home/alice/index.html)" = 'site of alice'
test "$(readlink /home/alice/access-logs)" = /etc/apache2/logs/domlogs/alice
test "$(grep -c alice /lab/calls)" = 1
test "$(keys)" = $((first+1)) && test "$(sha256sum "$own")" = "$sum"
test -z "$(find /etc/thebackup -name '.returning-*')"
state=$(ctl '{"Action":"status","Account":"alice"}')
printf %s "$state"|field '$d->{State}{Schedule} eq "05:15"&&$d->{State}{Calendar}{Zone} eq "'"$zone"'"&&$d->{State}{ExpiryHold}&&@{$d->{State}{Points}}==2&&!@{$d->{State}{Jobs}||[]}?1:0'|grep -qx 1
ctl '{"Action":"backup","Account":"alice"}' >/dev/null;finish alice
test "$(ctl '{"Action":"checkStorage","Account":"alice"}'|field '$d->{StorageCheck}{Points}')" = 3
echo 'PASS: an older backup came back, survived a restart, kept its history and accepts new backups'
seen=$(ctl "$(look dora)")
test "$(printf %s "$seen"|field 'join "|",$d->{Found}[0]{Name},$d->{Found}[0]{Folder} =~ /^dora/?1:0,scalar @{$d->{Found}[0]{Points}}')" = 'dorothy|1|1'
request=$(back dora "$(point dora 0)")
refuse . "$request"
ctl "${request/\"Account\":\"dora\"/\"Account\":\"dorothy\"}" >/dev/null
wait_for dorothy
test "$(cat /home/dorothy/index.html)" = 'after the rename';test ! -e /var/cpanel/users/dora
kept=$(ctl '{"Action":"status","Account":"dorothy"}'|field 'join " ",map {$_->{ID}} @{$d->{State}{Points}}')
test "$(wc -w <<<"$kept")" = 2
test "$(basename "$(thebackup recover dorothy "${kept##* }")")" = cpmove-dora
echo 'PASS: a renamed account came back under its present name, with the backups of its former one'
exit
fi
test "$(ctl "$(look carol)"|field '$d->{Found}[0]{Encrypted}&&!$d->{Found}[0]{Points}?1:0')" = 1
refuse 'does not open' "$(look carol "$(printf '0%.0s' $(seq 64))")"
test "$(ctl "$(look carol "$key")"|field 'scalar @{$d->{Found}[0]{Points}}')" = 1
if ls /var/lib/thebackup/.found-key-* 2>/dev/null;then exit 1;fi
refuse . '{"Action":"readFound","Destination":"storagebox","Path":"../../etc"}'
refuse . '{"Action":"readFound","Destination":"storagebox","Path":"photos"}'
refuse 'still exists' "$(back bob "$(point bob 0)")"
own=$(point broken 0)
refuse . "$(back broken "$own"|sed 's/"Account":"broken"/"Account":"carol"/')"
if back broken "$own"|su -s /bin/sh bob -c '/usr/local/thebackup/thebackup ctl' >/dev/null 2>&1;then exit 1;fi
test ! -e /etc/thebackup/broken.json && test ! -e /lab/calls
echo 'PASS: accounts read without any saved settings, wrong key, existing account and customers refused'
# A key that did not come from here stays, whoever it belongs to.
echo foreign >"/etc/thebackup/$broken.key";chmod 600 "/etc/thebackup/$broken.key"
refuse 'in use' "$(back broken "$own")"
echo other >"/etc/thebackup/.returning-$broken";chmod 600 "/etc/thebackup/.returning-$broken"
refuse 'in use' "$(back broken "$own")"
test "$(cat "/etc/thebackup/$broken.key")" = foreign && test ! -e /etc/thebackup/broken.json
rm "/etc/thebackup/$broken.key"
# A typed key goes the same way. Without the saved account this is the moment before it.
crash saved "$(back carol "$(point carol 0 "$key")" "$key")"
stop;rm /etc/thebackup/carol.json;start
echo 'PASS: a foreign key is never touched'
# Every request first shows the restore conditions, and goes on once they are accepted.
condition(){ ctl "{\"Action\":\"saveCondition\",\"Approval\":\"$(ctl '{"Action":"restoreConditions"}'|field '$d->{Conditions}{Revision}')\",\"Condition\":{\"Text\":\"$1\"}}" >/dev/null; }
condition 'Tell the customer first'
agreed(){
 local answer
 if ctl "$1" >/dev/null 2>&1;then echo 'no conditions shown';exit 1;fi
 answer=$(field 'JSON::PP->new->encode({Ticket=>$d->{Ticket},Accepted=>[map {$_->{ID}} @{$d->{Items}}]})' </tmp/reply)
 ctl "${1%\}},\"Acceptance\":$answer}" >/dev/null
}
# Other conditions stop an account that still waits. Nothing has reached cPanel,
# so the same window can start it again.
queue(){ ctl "{\"Action\":\"queueLimits\",\"Limits\":{\"Paused\":$1,\"Workers\":2,\"BackupWorkers\":2}}" >/dev/null; }
queue true
agreed "$(back carol "$(point carol 0 "$key")" "$key")"
condition 'Check the address'
queue false
for i in $(seq 100);do if ctl '{"Action":"status","Account":"carol"}'|grep -q '"State":"Conflict"';then break;fi;sleep .1;done
test "$(ctl '{"Action":"findAccounts","Destination":"storagebox"}'|field 'join(" ",map {$_->{Name}.($_->{Present}?"!":"")} @{$d->{Found}})')" = 'bob! broken carol'
# Two at once: the encrypted one with its key, and one that cPanel rejects.
agreed "$(back broken "$own")"
agreed "$(back carol "$(point carol 0 "$key")" "$key")"
wait_for carol
test "$(cat /home/carol/index.html)" = 'site of carol'
ctl '{"Action":"storage"}'|field '(grep {$_->{Account} eq "carol"} @{$d->{Storage}{Repositories}})[0]->{Open}?1:0'|grep -qx 0
ctl '{"Action":"status","Account":"broken"}'|field '$d->{Recovery}{LastCreation}{State} eq "Partial"&&$d->{Recovery}{LastCreation}{Unconfirmed}?1:0'|grep -qx 1
stop
start
sleep 1
refuse 'still exists' "$(back broken "$own")"
test "$(active broken)" = 0 && test "$(grep -c broken /lab/calls)" = 1
if grep -rqF "$secret" /etc/thebackup /var/lib/thebackup /tmp/service.log||grep -qF "$key" /tmp/service.log;then echo 'secret was stored';exit 1;fi
echo 'PASS: encrypted account came back with its key, a rejected one stays on hold and is never repeated'
