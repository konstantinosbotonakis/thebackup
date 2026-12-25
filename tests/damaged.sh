#!/bin/bash
# The saved files of single accounts are damaged. Everybody else keeps working,
# and nothing treats a damaged account as a new or a deleted one.
set -Eeuo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
mkdir -p /usr/local/thebackup /usr/local/cpanel/{scripts,bin,whostmgr/addonfeatures} /run/thebackup /var/cpanel/{users,suspended}
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
account(){
 adduser -D "$1"
 printf 'USER=%s\nDNS=%s.example.test\nSTARTDATE=%s\nOWNER=root\n' "$1" "$1" "$2" >"/var/cpanel/users/$1"
}
names=(good settings keyless state env)
for u in "${names[@]}";do account "$u" 123;done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
name="${@: -2:1}" dest="${!#}/cpmove-${@: -2:1}"
mkdir -p "$dest"/{homedir,cp}
echo "site of $name" >"$dest/homedir/index.html"
cp "/var/cpanel/users/$name" "$dest/cp/$name"
SCRIPT
cat >/usr/local/cpanel/bin/whmapi1 <<'SCRIPT'
#!/bin/sh
echo "$*" >>/lab/whm
echo '{"metadata":{"result":1,"reason":"OK"},"data":{"accounts":[]}}'
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct /usr/local/cpanel/bin/whmapi1
rm -f /usr/sbin/sendmail
printf '#!/bin/sh\ncat >>/lab/captured\n' >/usr/sbin/sendmail
chmod 755 /usr/sbin/sendmail
start(){
 rm -f /run/thebackup/panel.sock
 thebackup serve 2>>/lab/log &
 pid=$!
 for i in $(seq 100);do if thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 return 1
}
stop(){ kill "$pid";wait "$pid"||:;unset pid; }
letters(){ for i in $(seq 50);do n=$(grep -c '^Subject: ' /lab/captured 2>/dev/null||:);if [[ ${n:-0} = "$1" ]];then return;fi;sleep .1;done;echo "${n:-0} letters, not $1";return 1; }
trap 'echo "failed at line $LINENO: $BASH_COMMAND";tail -8 /lab/log' ERR
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
ctl(){ printf '%s' "$1"|thebackup ctl >/lab/reply||{ cat /lab/reply >&2;return 1; };cat /lab/reply; }
refuse(){ if ctl "$2" >/lab/out 2>&1;then echo "unexpected success ${BASH_LINENO[0]}";exit 1;fi;grep -q "$1" /lab/out||{ cat /lab/out;exit 1; }; }
field(){ perl -MJSON::PP -0777 -ne "my \$d=decode_json(\$_);my \$v=$1;print \$v//''"; }
job(){ ctl "{\"Action\":\"status\",\"Account\":\"$1\"}"|field '$d->{State}{Jobs}[0]{State}'; }
finish(){ for i in $(seq 240);do now=$(job "$1");if [[ $now = Completed ]];then return;fi;[[ $now = Queued || $now = Running ]]||{ echo "job $now";return 1; };sleep .2;done;return 1; }
listed(){ ctl '{"Action":"list"}'|field 'join " ",map{$_->{Name}.($_->{Damaged}?":damaged":"")}@{$d->{Accounts}}'; }
tree(){ (cd /etc/thebackup && find . -type f ! -name destinations|sort|xargs sha256sum); }
echo 'thebackup:TheBackup' >/usr/local/cpanel/whostmgr/addonfeatures/thebackup
start
ctl '{"Action":"saveMonitorDelivery","Delivery":{"Email":"ops@example.invalid","Frequency":"daily"}}' >/dev/null
for u in "${names[@]}";do ctl "{\"Action\":\"enrol\",\"Account\":\"$u\",\"Destination\":\"local\"}" >/dev/null;done
for u in "${names[@]}";do ctl "{\"Action\":\"backup\",\"Account\":\"$u\"}" >/dev/null;done
for u in "${names[@]}";do finish "$u";done
stop
head -c 36 /dev/urandom|base64 >/lab/vault-key
chmod 600 /lab/vault-key
vault(){ thebackup vault "$1" /lab/vault /lab/vault-key "${@:2}"; }
vault init
vault backup
vault schedule off
id(){ perl -MJSON::PP -0777 -ne 'print decode_json($_)->{ID}' "/etc/thebackup/$1.json"; }
cp -a /etc/thebackup /lab/config
cp -a "/var/lib/thebackup/$(id state)/state.json" /lab/state.json

echo '{"Name":"settings"' >/etc/thebackup/settings.json
rm "/etc/thebackup/$(id keyless).key"
echo '{"Jobs":[' >"/var/lib/thebackup/$(id state)/state.json"
(umask 077;echo 'this is not a setting' >/etc/thebackup/env.env)
tree >/lab/before
: >/lab/whm
start
test "$(listed)" = 'env:damaged good keyless:damaged settings:damaged state:damaged'
for word in 'settings cannot be read.*its settings in /etc/thebackup/settings.json' 'keyless cannot be read.*its key' 'state cannot be read.*its job history' 'env cannot be read.*its storage settings in /etc/thebackup/env.env';do grep -q "the account $word" /lab/log;done
ctl '{"Action":"backup","Account":"good"}' >/dev/null
finish good
letters 1
test "$(tr -d '\r' </lab/captured|grep -A5 'cannot be read:$'|xargs)" = 'The backups of these accounts have stopped, because their saved files cannot be read: env keyless settings state'
echo 'PASS: four damaged accounts are named, also by mail, and the healthy one works'

for u in settings keyless state env;do
 refuse 'cannot be read' "{\"Action\":\"enrol\",\"Account\":\"$u\",\"Destination\":\"local\"}"
 refuse 'cannot be read' "{\"Action\":\"status\",\"Account\":\"$u\"}"
done
test -z "$(ctl '{"Action":"discover"}'|field 'join " ",map{$_->{Name}}@{$d->{Candidates}||[]}')"
test "$(ctl '{"Action":"accountChoices"}'|field 'join " ",map{$_->{Name}}@{$d->{Choices}{Accounts}}')" = good
test "$(ctl '{"Action":"list"}'|field '$d->{Others}||0')" = 0
approval=$(ctl '{"Action":"accountChoices"}'|field '$d->{GroupProfiles}{local}')
refuse 'cannot be read' "{\"Action\":\"switchOn\",\"Account\":\"settings\",\"Destination\":\"local\",\"Approval\":\"$approval\"}"
# Rules for new and for deleted accounts leave them alone.
for u in settings keyless;do sed -i "s/^STARTDATE=.*/STARTDATE=$(($(date +%s)+100))/" "/var/cpanel/users/$u";done
ctl "{\"Action\":\"newAccountsOn\",\"Destination\":\"local\",\"Approval\":\"$approval\"}" >/dev/null
deluser state;rm /var/cpanel/users/state
stop;start;sleep 2
test "$(listed)" = 'env:damaged good keyless:damaged settings:damaged state:damaged'
test -z "$(ctl '{"Action":"deletedAccounts"}'|field 'join " ",map{$_->{Name}}@{$d->{Deleted}{Accounts}}')"
refuse 'Another job\|changed\|denied\|deleted accounts' "{\"Action\":\"removeDeleted\",\"Account\":\"state\",\"Confirmation\":\"state\",\"Approval\":\"$(perl -MJSON::PP -0777 -ne 'print decode_json($_)->{ID}' /lab/config/state.json)\"}"
found=$(ctl "{\"Action\":\"findAccounts\",\"Destination\":\"local\"}"|field 'join " ",map{$_->{Name}.($_->{Present}?":present":":free")}@{$d->{Found}}')
[[ $found = *state:present* && $found = *settings:present* ]]
refuse 'cannot be read' "{\"Action\":\"bringBack\",\"Destination\":\"local\",\"Account\":\"state\",\"Path\":\"state\",\"ID\":\"$(printf %064d 1)\"}"
if grep -q 'settings\|keyless\|user=state\|user=env' /lab/whm;then cat /lab/whm;exit 1;fi
tree >/lab/after
cmp /lab/before /lab/after
echo 'PASS: no enrolment, no switch, no new key, no rule and no changed file'

copies(){ vault points|perl -MJSON::PP -0777 -ne 'print scalar @{decode_json($_)}'; }
test "$(copies)" = 1
ctl '{"Action":"vaultBackup"}' >/dev/null
for i in $(seq 100);do s=$(ctl '{"Action":"vaultStatus"}'|field '$d->{Vault}{Status}');if [[ $s != Queued && $s != Running ]];then break;fi;sleep .2;done
test "$s" = Failed
ctl '{"Action":"vaultStatus"}'|grep -q 'The vault cannot be saved.*env, keyless, settings, state'
if vault backup >/lab/out 2>&1;then exit 1;fi
test "$(copies)" = 1
if grep -q Problem /var/lib/thebackup/vault-schedule.json;then exit 1;fi
sleep 2;letters 1
echo 'PASS: the vault reports the problem and saves no incomplete copy'

# Repaired files work again after a restart, with the old backups and jobs.
stop
cp -a /lab/config/. /etc/thebackup/
rm /etc/thebackup/env.env
adduser -D state;cp /var/cpanel/users/env /var/cpanel/users/state
cp -a /lab/state.json "/var/lib/thebackup/$(id state)/state.json"
start
test "$(listed)" = 'env good keyless settings state'
for u in settings keyless state env;do test "$(ctl "{\"Action\":\"status\",\"Account\":\"$u\"}"|field 'scalar @{$d->{State}{Points}}')" = 1;done
sleep 2;letters 1
stop
(umask 077;echo 'this is not a setting' >/etc/thebackup/env.env)
start
letters 2
test "$(tr -d '\r' </lab/captured|grep -A3 'cannot be read:$'|tail -n 2|xargs)" = env
rm /etc/thebackup/env.env
echo 'PASS: repaired accounts continue with their backups, and only a change brings another message'

# Two accounts with one key could expire each other's backups.
stop
sed 's/"Name":"good"/"Name":"twin"/' /etc/thebackup/good.json >/etc/thebackup/twin.json
chmod 600 /etc/thebackup/twin.json
for damage in no yes;do
 if [[ $damage = yes ]];then sed -i 's/"GID":[0-9]*/"GID":0,"Repo":""/' /etc/thebackup/twin.json;fi
 if thebackup serve >/lab/out 2>&1;then exit 1;fi
 grep -q 'two accounts use the same key: good and twin' /lab/out || { cat /lab/out;exit 1; }
done
echo 'PASS: two accounts with one key stop the service, and both are named'
