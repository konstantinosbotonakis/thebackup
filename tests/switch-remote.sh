#!/bin/bash
# Switch accounts on when their address on SFTP or S3 is not free, or when the
# server is gone. sftp.sh and s3.sh run it, each with its own kind.
set -Eeuo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
kind=$1 pid= store=
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/{users,suspended} /srv/reports /lab
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
export PATH=/usr/local/thebackup:$PATH
names=(alice bob carol dora emma)
for u in "${names[@]}";do
 adduser -D "$u"
 printf 'USER=%s\nDNS=%s.example.test\nSTARTDATE=123\nOWNER=root\n' "$u" "$u" >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
mkdir -p "${!#}/cpmove-${@: -2:1}/homedir"
echo "site of ${@: -2:1}" >"${!#}/cpmove-${@: -2:1}/homedir/index.html"
SCRIPT
# The disk of this server fills up right after the repository was created.
cat >/usr/local/thebackup/restic <<'SCRIPT'
#!/bin/bash
/restic "$@"
code=$?
if [[ $1 = init && -e /lab/full ]];then
 rm /lab/full
 mv /etc/thebackup /etc/thebackup.away
 : >/etc/thebackup
fi
exit $code
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct /usr/local/thebackup/restic
if [[ $kind = sftp ]];then
 far=/lab/place place=sftp:lab:/lab/place
 mkdir -m 700 "$far"
 storage_up(){ /usr/sbin/sshd -h /tmp/hostkey -o ListenAddress=127.0.0.1 -o PasswordAuthentication=no -o PermitRootLogin=prohibit-password -o PerSourcePenalties=no; }
 storage_down(){ pkill -f 'sshd.* -h /tmp/hostkey'||:; }
 storage_down;port=22
else
 far=/lab/s3/thebackup/place place=s3:http://127.0.0.1:19001/thebackup/place port=19001
 mkdir -p "$far"
 export AWS_ACCESS_KEY_ID=labuser AWS_SECRET_ACCESS_KEY=$(head -c 24 /dev/urandom|base64|tr '+/' xy) AWS_DEFAULT_REGION=us-east-1
 storage_up(){ RCLONE_AUTH_KEY="\"$AWS_ACCESS_KEY_ID,$AWS_SECRET_ACCESS_KEY\"" /rclone serve s3 /lab/s3 --addr 127.0.0.1:19001 >/lab/s3.log 2>&1 & store=$!; }
 storage_down(){ kill "$store";wait "$store"||:; }
 for u in "${names[@]}" reports;do (umask 077;printf 'AWS_ACCESS_KEY_ID=%s\nAWS_SECRET_ACCESS_KEY=%s\nAWS_DEFAULT_REGION=us-east-1\n' "$AWS_ACCESS_KEY_ID" "$AWS_SECRET_ACCESS_KEY" >"/etc/thebackup/$u.env");done
fi
up(){ storage_up;for i in $(seq 100);do if (echo >"/dev/tcp/127.0.0.1/$port") 2>/dev/null;then return;fi;sleep .1;done;return 1; }
trap 'echo "$kind failed at line $LINENO: $BASH_COMMAND";tail -n 6 /lab/log /lab/s3.log 2>/dev/null||:' ERR
trap 'for p in $pid $store;do kill "$p" 2>/dev/null||:;done' EXIT
up
(umask 077;printf '{"far":"%s"}' "$place" >/etc/thebackup/destinations)
# Another account of this server already keeps its backups at the last address.
thebackup enrol-directory reports /srv/reports "$place/emma" >/dev/null
# The second address belongs to somebody else, with a backup in it.
head -c 32 /dev/urandom|base64 >/lab/theirs
theirs(){ RESTIC_PASSWORD_FILE=/lab/theirs RESTIC_CACHE_DIR=/lab/cache /restic -r "$place/bob" "$@"; }
theirs init >/dev/null
theirs backup /srv/reports >/dev/null
# The third was left unfinished.
RESTIC_PASSWORD_FILE=/lab/theirs /restic -r "$place/carol" init >/dev/null
storage_down
rm "$far/carol/config"
up
thebackup serve 2>>/lab/log &
pid=$!
for i in $(seq 100);do if test -S /run/thebackup/panel.sock;then break;fi;sleep .1;done
ctl(){ printf '%s' "$1"|thebackup ctl; }
field(){ perl -MJSON::PP -0777 -ne "my \$d=decode_json(\$_);my \$v=$1;print \$v//''"; }
approval=$(ctl '{"Action":"accountChoices"}'|field '$d->{GroupProfiles}{far}')
# Shows the reason when it should have worked.
works(){ on "$1" || { echo "$1:";cat /lab/reply;tail -n 3 /lab/log;return 1; }; }
on(){ ctl "{\"Action\":\"switchOn\",\"Account\":\"$1\",\"Destination\":\"far\",\"Approval\":\"$approval\",\"Schedule\":\"04:00\",\"Retention\":{\"Last\":2}}" >/lab/reply 2>&1; }
finish(){
 for i in $(seq 240);do
  now=$(ctl "{\"Action\":\"status\",\"Account\":\"$1\"}"|field '$d->{State}{Jobs}[0]{State}')
  if [[ $now = Completed ]];then return;fi
  [[ $now = Queued || $now = Running ]]||{ echo "job $now";return 1; }
  sleep .2
 done
 return 1
}
address(){ perl -MJSON::PP -0777 -ne 'my $a=decode_json($_);print $a->{Repo} eq "'"$place/$1"'" ? "plain" : $a->{Repo} eq "'"$place/$1"'-$a->{ID}" ? "own" : $a->{Repo}' "/etc/thebackup/$1.json"; }
tree(){ (cd "$far/$1" && find . -type f|sort|xargs sha256sum); }

touch /lab/full
if on alice;then exit 1;fi
rm /etc/thebackup;mv /etc/thebackup.away /etc/thebackup
test ! -e /etc/thebackup/alice.json
test -e "$far/alice/config"
for u in alice bob carol;do tree "$u" >"/lab/$u.before";done
works alice
finish alice
test "$(address alice)" = own
echo "PASS: $kind, a failed attempt does not stop the next one"

for u in bob carol;do works "$u";finish "$u";test "$(address "$u")" = own;done
for u in alice bob carol;do tree "$u"|cmp - "/lab/$u.before";done
test "$(theirs snapshots --no-lock --json|perl -MJSON::PP -0777 -ne 'print scalar @{decode_json($_)}')" = 1
# One key for each account. A key that no repository knows is not kept.
for u in bob carol;do id=$(field '$d->{ID}' <"/etc/thebackup/$u.json");test -s "/etc/thebackup/$id.key";done
test "$(ls /etc/thebackup/*.key|wc -l)" = 5
echo "PASS: $kind, the repository of somebody else stays as it is"

if on emma;then exit 1;fi
grep -q 'in use' /lab/reply
test ! -e /etc/thebackup/emma.json
test "$(ls "$far"|grep -c '^emma')" = 1
echo "PASS: $kind, the address of another account is refused"

storage_down
for i in $(seq 50);do if ! (echo >"/dev/tcp/127.0.0.1/$port") 2>/dev/null;then break;fi;sleep .1;done
if (echo >"/dev/tcp/127.0.0.1/$port") 2>/dev/null;then echo 'the storage place is still there';exit 1;fi
start=$SECONDS
if on dora;then exit 1;fi
test $((SECONDS-start)) -lt 100
test ! -e /etc/thebackup/dora.json
test -z "$(ls "$far"|grep '^dora'||:)"
up
works dora
finish dora
test "$(address dora)" = plain
echo "PASS: $kind, a storage place that cannot be reached changes nothing"
