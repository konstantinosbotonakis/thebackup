#!/bin/bash
# Real restic and Unix peers with a synthetic cpmove producer.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
adduser -D alice
printf 'STARTDATE=123\nOWNER=root\n' >/var/cpanel/users/alice
adduser -D bob
printf 'STARTDATE=124\nOWNER=partner\nPLAN=shop\nDNS=bob.example.test\n' >/var/cpanel/users/bob
cat >/usr/local/cpanel/bin/whmapi1 <<'SH'
#!/bin/bash
read -r request || test -n "$request"
case "$request" in
 *get_ftp_daemon_info*) data='{"enabled":1,"name":"pure-ftpd","supports":{"quota":1}}';;
 *list_ftp_with_disk*) data='[]';;
 *) exit 1;;
esac
printf '{"metadata":{"result":1},"data":{"uapi":{"status":1,"data":%s}}}' "$data"
SH
chmod +x /usr/local/cpanel/bin/whmapi1
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
test "$1" = --incremental
echo "$*" >/tmp/pkg-options
stage=${!#}
user=${@: -2:1}
dest="$stage/cpmove-$user"
mkdir -p "$dest"/{mysql,cron,cp,dnszones,ssl,proftpd,psql}
# Always emit extra directories to verify the storage selection itself.
echo sql >"$dest/mysql/alice_shop.sql"
echo cron >"$dest/cron/alice"
echo settings >"$dest/cp/alice"
echo zone >"$dest/dnszones/example.test.db"
echo test >"$dest/ssl/example.pem"
echo ftp >"$dest/proftpd/alice"
echo pg >"$dest/psql/sample"
if [[ " $* " != *' --skiphomedir '* ]];then
 mkdir -p "$dest/homedir"/{public_html/cache,mail,tmp}
 echo html >"$dest/homedir/public_html/index.php"
 echo stale >"$dest/homedir/public_html/cache/temp"
 echo private >"$dest/homedir/private.log"
 echo mail >"$dest/homedir/mail/example"
fi
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct
thebackup enrol alice /tmp/repo-alice
thebackup enrol bob /tmp/repo-bob
mkdir -p /srv/files/data
echo retain >/srv/files/data/readme
echo skip >/srv/files/data/cache.log
thebackup enrol-directory reports /srv/files /tmp/repo-reports
start_queue(){
 thebackup serve &
 pid=$!
 for i in $(seq 100); do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
start_queue
trap 'kill "$pid";wait "$pid"' EXIT
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
denied(){ if ctl "$1" "$2" >/dev/null 2>&1;then echo 'Unexpected access';exit 1;fi; }
waitjob(){
 for n in $(seq 180); do
  status=$(ctl root "{\"Action\":\"status\",\"Account\":\"$account\"}")
  current=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == Completed ]];then return;fi
  if [[ $current != Queued && $current != Running ]]; then echo "got $current";exit 1;fi
  sleep .25
 done
 exit 1
}
save(){
 result=$(ctl root "$(printf '{"Account":"%s","Action":"savePlan","Plan":%s}' "$account" "$1")")
 plan=$(printf %s "$result" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[-1]{ID}')
 test "${#plan}" = 64
}
runjob(){
 cmd=$(printf '{"Action":"backup","Account":"%s","PlanID":"%s"}' "$account" "$plan")
 denied alice "$cmd"
 ctl root "$cmd" >/dev/null
 waitjob
 point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
 test "${#point}" = 64
 copy=$(thebackup recover "$account" "$point")
}
account=alice
denied alice '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Test","Scope":{"Parts":["home"]}}}'
denied root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Bad","Scope":{"Parts":["home"],"Include":["../mysql"]}}}'
save '{"Name":"Private SQL schedule","Scope":{"Parts":["mysql"]}}'
kill "$pid";wait "$pid";start_queue
runjob
grep -q -- '--skiphomedir' /tmp/pkg-options
test -f "$copy/mysql/alice_shop.sql"
test ! -e "$copy/homedir"
test ! -e "$copy/cp"
test "$(basename "$copy")" = partial-alice
sqlpoint=$point
options=$(printf '{"Action":"planTargets","Account":"alice","PlanID":"%s"}' "$plan")
denied alice "$options"
options=$(ctl root "$options")
[[ $options = *bob.example.test* && $options = *partner* && $options = *shop* && $options != *reports* ]]
batch=$(printf '{"Action":"copyPlan","Account":"alice","PlanID":"%s","Targets":["bob"]}' "$plan")
denied alice "$batch"
denied root "$(printf '{"Action":"copyPlan","Account":"alice","PlanID":"%s","Targets":["bob","reports"]}' "$plan")"
ctl root "$batch" | grep -q '"Saved":true'
ctl root "$batch" | grep -q 'name already in use'
other=$(ctl root '{"Action":"status","Account":"bob"}')
[[ $other = *'"Disabled":true'* && $other != *"$plan"* && $other = *'"Jobs":null'* ]]
echo 'PASS: owner, domain and package filters, root-only paused job copies, duplicate name protection'
result=$(ctl alice '{"Action":"status","Account":"alice"}')
[[ $result != *"Private SQL"* && $result != *"$sqlpoint"* ]]
ctl root '{"Action":"policy","Account":"alice","DatabaseRecovery":true}' >/dev/null
ctl alice '{"Action":"status","Account":"alice"}' | grep -q "$sqlpoint"
save '{"Name":"Web files","Scope":{"Parts":["home"],"Exclude":["public_html/cache","**/*.log"]}}'
runjob
grep -q -- '--skipmysql' /tmp/pkg-options
grep -q -- '--skipmail' /tmp/pkg-options
test -f "$copy/homedir/public_html/index.php"
for name in homedir/mail homedir/public_html/cache homedir/private.log mysql cron;do test ! -e "$copy/$name";done
denied alice "$(printf '{"Action":"compare","Account":"alice","ID":"%s","Before":"%s"}' "$point" "$sqlpoint")"
ctl root "$(printf '{"Action":"removePlan","Account":"alice","PlanID":"%s"}' "$plan")" >/dev/null
thebackup points alice | grep -q "$point"
save '{"Name":"Mail and server settings","Scope":{"Parts":["mail","dns","ssl","cron","ftp","settings","postgres"]}}'
runjob
for name in homedir/mail/example dnszones/example.test.db ssl/example.pem cron/alice proftpd/alice cp/alice psql/sample;do test -f "$copy/$name";done
test ! -e "$copy/homedir/public_html"
test ! -e "$copy/mysql"
# Simulate a missing Unix/cPanel account only inside this container.
mv /var/cpanel/users/alice /tmp/alice.metadata
sed -i 's/^alice:/labremoved:/' /etc/passwd
printf '#!/bin/sh\ntouch /tmp/entered-restorepkg\n' >/usr/local/cpanel/scripts/restorepkg
chmod 755 /usr/local/cpanel/scripts/restorepkg
if thebackup restore-missing alice "$sqlpoint" --confirm-new-account > /tmp/guard 2>&1;then exit 1;fi
grep -q 'complete account snapshot' /tmp/guard
test ! -e /tmp/entered-restorepkg
echo 'PASS: offline restore-missing refused a partial snapshot before calling cPanel'
account=reports
save '{"Name":"Directory subset","Scope":{"Parts":["directory"],"Include":["data"],"Exclude":["**/*.log"]}}'
runjob
test -f "$copy/data/readme"
test ! -f "$copy/data/cache.log"
echo 'PASS: scoped account and server jobs, masks, filtered recovery, permissions, restart and history preservation'
