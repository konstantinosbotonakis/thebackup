#!/bin/bash
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
source /tests/database-client.sh
touch /tmp/thebackup-sql-lab
mkdir -p /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
cp /tests/whm-mysql.pl /usr/local/cpanel/bin/whmapi1
chmod +x /usr/local/cpanel/bin/whmapi1
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner; do
 useradd -m "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
dest="${!#}/cpmove-alice"
mkdir -p "$dest/homedir" "$dest/mysql"
if [[ " $* " == *' --dbbackup=all '* ]];then
 mariadb-dump -uroot --skip-comments --single-transaction alice_live | gzip >"$dest/mysql/alice_live.sql.gz"
 mariadb-dump -uroot --skip-comments --single-transaction alice_sandbox >"$dest/mysql/alice_sandbox.sql"
 mariadb-dump -uroot --skip-comments --single-transaction bob_live >"$dest/mysql/bob_live.sql"
 echo "Account-wide grants" >"$dest/mysql.sql"
 exit 0
fi
gzip -c /tmp/original.sql >"$dest/mysql/alice_shop.sql.gz"
echo "GRANT failure" >"$dest/mysql/grants.txt"
echo "CREATE TABLE bob_live.forbidden(id int);" >"$dest/mysql/alice_bad.sql"
echo "SELECT SLEEP(60);" >"$dest/mysql/alice_slow.sql"
cp /tmp/cut.sql "$dest/mysql/alice_cut.sql"
ln -s /etc/passwd "$dest/mysql/fake.sql"
SCRIPT
chmod +x /usr/local/cpanel/scripts/pkgacct
thebackup enrol alice /tmp/repo-alice --reseller
start_queue(){
 thebackup serve &
 worker=$!
 for i in $(seq 100); do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
start_queue
trap 'kill "$worker" "$pid";wait "$worker";wait "$pid"' EXIT
ctl(){ printf '%s' "$2" | runuser -u "$1" -- /usr/local/thebackup/thebackup ctl; }
denied(){ if ctl "$1" "$2" >/dev/null 2>&1; then echo 'Unexpected access';exit 1;fi; }
status_record(){
 result=$(ctl root '{"Action":"status","Account":"alice"}')
}
value(){ printf %s "$result" | FIELD=$1 perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{$ENV{FIELD}} // ""'; }
waitjob(){
 for n in $(seq 150); do
  status_record
  latest=$(value State)
  if [[ $latest = "$1" ]]; then return;fi
  if [[ $latest != Running && $latest != Queued ]];then echo "Got $latest, wanted $1";exit 1;fi
  sleep .2
 done
 exit 1
}
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
point=$(printf %s "$result" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
request(){ printf '{"Account":"alice","Action":"%s","ID":"%s","Path":"mysql/%s"}' "$1" "$point" "$2"; }
denied alice "$(request databases '')"
ctl root '{"Action":"policy","Account":"alice","DatabaseRecovery":true}' >/dev/null
denied bob "$(request databases '')"
denied partner "$(request databases '')"
entries=$(ctl alice "$(request databases '')")
[[ $entries = *alice_shop.sql.gz* && $entries != *fake.sql* && $entries != *grants.txt* ]]
denied alice "$(request restoreDatabase grants.txt)"
denied partner "$(request restoreDatabase alice_shop.sql.gz)"
ctl alice "$(request downloadDatabase alice_shop.sql.gz)" >/dev/null
waitjob Completed
fetch=$(printf '{"Action":"fetch","Account":"alice","ID":"%s"}' "$(value ID)")
ctl alice "$fetch" | gzip -dc | cmp - /tmp/original.sql
ctl root '{"Action":"policy","Account":"alice"}' >/dev/null
denied alice "$fetch"
ctl root '{"Action":"policy","Account":"alice","DatabaseRecovery":true}' >/dev/null
no_user(){
 remaining=$(mariadb -uroot -N -e "SELECT COUNT(*) FROM information_schema.processlist WHERE USER REGEXP '^alice_t[a-f0-9]{14}$'")
 if [[ $remaining != 0 ]];then echo "Blocked cleanup: $remaining import sessions still active after $latest";exit 1;fi
 test "$(mariadb -uroot -N -e "SELECT COUNT(*) FROM mysql.user WHERE User REGEXP '^alice_t[a-f0-9]{14}$'")" = 0
}
ctl alice "$(request restoreDatabase alice_shop.sql.gz)" >/dev/null
waitjob Completed
newdb=$(value Result)
[[ $newdb =~ ^alice_tb[a-f0-9]{12}$ ]]
test "$(value Tables)" = 2
test "$(mariadb -uroot -N -e "SELECT name FROM $newdb.inventory WHERE id=1")" = desk
no_user
# A plan without room for another database gets an explanation.
touch /tmp/thebackup-sql-full
ctl alice "$(request restoreDatabase alice_shop.sql.gz)" >/dev/null
waitjob Failed
[[ $(value Problem) = *'allows no more databases'* ]]
test -z "$(value Result)"
no_user
rm /tmp/thebackup-sql-full
ctl alice "$(request restoreDatabase alice_bad.sql)" >/dev/null
waitjob Failed
[[ $(value Problem) = *'needs more rights than a restore has'* ]]
no_user
ctl alice "$(request restoreDatabase alice_cut.sql)" >/dev/null
waitjob Failed
[[ $(value Problem) = *'stops in the middle'* ]]
no_user
test "$(mariadb -uroot -N -e 'SHOW TABLES FROM bob_live')" = ''
test "$(mariadb -uroot -N -e 'SELECT name FROM alice_live.inventory WHERE id=1')" = modified
start_slow(){
 ctl alice "$(request restoreDatabase alice_slow.sql)" >/dev/null
 for n in $(seq 150); do
  if [[ $(mariadb -uroot -N -e "SELECT COUNT(*) FROM information_schema.processlist WHERE USER REGEXP '^alice_t[a-f0-9]{14}$' AND INFO LIKE 'SELECT SLEEP%'") = 1 ]];then
   status_record
   test -n "$(value CleanupUser)"
   return
  fi
  sleep .2
 done
 exit 1
}
start_slow
ctl alice "$(printf '{"Account":"alice","Action":"cancel","ID":"%s"}' "$(value ID)")" >/dev/null
waitjob Cancelled
no_user
# The database server ends during an import, for example without memory, and
# starts again. The login of the import must still go.
start_slow
kill -KILL "$pid"
if wait "$pid";then exit 1;fi
sleep 4
mariadbd --user=mysql --datadir=/tmp/db --skip-networking >>/tmp/engine.log 2>&1 &
pid=$!
waitjob Failed
[[ $(value Problem) = *'closed the connection'* ]]
no_user
test -z "$(value CleanupUser)"
start_slow
kill -KILL "$worker"
if wait "$worker";then exit 1;fi
start_queue
waitjob Interrupted
no_user
test -z "$(value CleanupUser)"
echo 'PASS: encrypted snapshot, owned SQL list, revocation, queued recovery, denied sibling writes and interrupted login cleanup'
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Selected SQL","Scope":{"Parts":["mysql"],"MySQL":{"Mode":"only","Names":["alice_live"]}}}}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[-1]{ID}')
test "${#plan}" = 64
ctl root "$(printf '{"Account":"alice","Action":"backup","PlanID":"%s"}' "$plan")" >/dev/null
waitjob Completed
point=$(printf %s "$result" | perl -MJSON::PP -0777 -ne 'my $pt=decode_json($_)->{State}{Points}[0];die unless $pt->{Partial} && $pt->{SelectedDatabases}==1;print $pt->{ID}')
copy=$(thebackup recover alice "$point")
test "$(find "$copy" -type f -printf '%P\n')" = mysql/alice_live.sql.gz
entries=$(ctl alice "$(request databases '')")
[[ $entries == *alice_live.sql.gz* && $entries != *sandbox* && $entries != *bob_live* ]]
grant(){
 local approval
 approval=$(ctl root '{"Action":"resellerPermissions","Account":"alice"}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Reseller}{Approval}')
 ctl root "$(printf '{"Action":"saveReseller","Account":"alice","Target":"partner","Approval":"%s","Rules":%s}' "$approval" "$1")" >/dev/null
}
grant '{"mysqlRestore":"allow","mysqlDownload":"deny","browse":"deny"}'
denied partner "$(request downloadDatabase alice_live.sql.gz)"
ctl partner "$(request restoreDatabase alice_live.sql.gz)" >/dev/null
waitjob Completed
newdb=$(value Result)
[[ $newdb =~ ^alice_tb[a-f0-9]{12}$ ]]
test "$(mariadb -uroot -N -e "SELECT name FROM $newdb.inventory WHERE id=1")" = modified
test "$(mariadb -uroot -N -e 'SELECT name FROM alice_live.inventory WHERE id=1')" = modified
test "$(mariadb -uroot -N -e 'SHOW TABLES FROM bob_live')" = ''
no_user
grant '{}'
denied partner "$(request restoreDatabase alice_live.sql.gz)"
echo 'PASS: reseller recovered a separate database without download permission, original and sibling unchanged'
# Conditions never substitute for the current database permission.
ctl root '{"Action":"saveCondition","Condition":{"Text":"Restore the selected database as a copy."}}' >/dev/null
restore=$(request restoreDatabase alice_live.sql.gz)
if review=$(ctl alice "$restore" 2>/tmp/condition-status);then exit 1;fi
grep -q '^428 ' /tmp/condition-status
accepted=$(printf %s "$review" | RESTORE="$restore" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);
 die unless @{$d->{Items}}==1 && $d->{Items}[0]{Text} eq "Restore the selected database as a copy.";
 my $q=decode_json($ENV{RESTORE});
 $q->{Acceptance}={Ticket=>$d->{Ticket},Accepted=>[$d->{Items}[0]{ID}]};
 print encode_json($q);')
ctl root '{"Action":"policy","Account":"alice"}' >/dev/null
denied alice "$accepted"
no_user
ctl root '{"Action":"policy","Account":"alice","DatabaseRecovery":true}' >/dev/null
denied partner "$accepted"
ctl alice "$accepted" >/dev/null
waitjob Completed
denied alice "$accepted"
echo 'PASS: accepted terms did not bypass database access, actor checks or single-use enforcement'
newdb=$(value Result)
[[ $newdb =~ ^alice_tb[a-f0-9]{12}$ ]]
test "$(mariadb -uroot -N -e "SELECT name FROM $newdb.inventory WHERE id=1")" = modified
test "$(mariadb -uroot -N -e 'SELECT name FROM alice_live.inventory WHERE id=1')" = modified
test "$(mariadb -uroot -N -e 'SHOW TABLES FROM bob_live')" = ''
no_user
echo 'PASS: selected MariaDB dump restored into a separate database, grants and sibling dumps absent'
# A shared job for files and databases also has to work for an account that has
# no databases.
mariadb -uroot -N -e "SELECT CONCAT('DROP DATABASE ',SCHEMA_NAME,';') FROM information_schema.SCHEMATA WHERE SCHEMA_NAME LIKE 'alice\\_%'" | mariadb -uroot
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
mkdir -p "${!#}"/cpmove-alice/{homedir/public_html,mysql}
echo shop >"${!#}/cpmove-alice/homedir/public_html/index.html"
SCRIPT
save(){
 local id
 id=$(ctl root "$(printf '{"Action":"savePlan","Account":"alice","Plan":{"Name":"%s","Scope":{"Parts":%s}}}' "$1" "$2")" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[-1]{ID}')
 ctl root "$(printf '{"Account":"alice","Action":"backup","PlanID":"%s"}' "$id")" >/dev/null
}
save 'Files and databases' '["home","mysql"]'
waitjob Completed
point=$(printf %s "$result" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
copy=$(thebackup recover alice "$point")
test "$(find "$copy" -type f -printf '%P\n')" = homedir/public_html/index.html
save 'Only databases' '["mysql"]'
waitjob Failed
echo 'PASS: files saved for an account without databases, a job for databases only still says that there are none'
