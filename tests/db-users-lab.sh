#!/bin/bash
set -Eeuo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
test ! -e /lab
mkdir -p /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
touch /lab/isolated
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
cp /tests/whm-db-users.pl /usr/local/cpanel/bin/whmapi1
chmod +x /usr/local/cpanel/bin/whmapi1
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner;do
 useradd -m "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
sql(){ mariadb -N -B -uroot "$@"; }
for i in $(seq 600);do if sql -e 'SELECT 1' >/dev/null 2>&1;then break;fi;sleep .1;done
test "$(sql -e 'SHOW DATABASES'|grep -Ec '^(alice|bob)_')" = 0
sql <<'SQL'
CREATE DATABASE alice_live;
CREATE DATABASE alice_sandbox;
CREATE DATABASE bob_live;
CREATE TABLE alice_live.inventory (id int PRIMARY KEY, title varchar(20));
INSERT INTO alice_live.inventory VALUES (1,'saved');
CREATE TABLE bob_live.inventory (id int PRIMARY KEY);
INSERT INTO bob_live.inventory VALUES(22);
CREATE USER 'alice_reader'@'localhost', 'alice_writer'@'localhost', 'alice_limited'@'localhost', 'alice_empty'@'localhost', 'alice_uncertain'@'localhost', 'bob_reader'@'localhost';
GRANT SELECT ON `alice\_live`.* TO 'alice_reader'@'localhost';
GRANT SELECT,INSERT ON `alice\_live`.* TO 'alice_writer'@'localhost';
GRANT UPDATE ON `alice\_sandbox`.* TO 'alice_writer'@'localhost';
GRANT SELECT ON `alice\_sandbox`.* TO 'alice_limited'@'localhost';
GRANT SELECT ON `alice\_live`.* TO 'alice_uncertain'@'localhost';
GRANT SELECT ON `bob\_live`.* TO 'bob_reader'@'localhost';
SQL
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
dest="${!#}/cpmove-alice"
mkdir -p "$dest"/{mysql,homedir}
if [[ " $* " == *' --skipmysql '* ]];then
 touch /lab/skipped
else
 mariadb-dump -uroot --skip-comments --single-transaction alice_live >"$dest/mysql/alice_live.sql"
 echo 'private native grant metadata' >"$dest/mysql.sql"
fi
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct
thebackup enrol alice /tmp/repo-alice --reseller
ctl(){ printf '%s' "$2"|runuser -u "$1" -- /usr/local/thebackup/thebackup ctl; }
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at ${BASH_LINENO[0]}";exit 1;fi; }
start(){
 thebackup serve 2>>/lab/server.log &
 pid=$!
 for i in $(seq 120);do if ctl root '{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
trap 'echo "database user test failed at line $LINENO" >&2;tail -5 /lab/server.log >&2' ERR
field(){ FIELD=$1 perl -MJSON::PP -0777 -ne 'my $o=decode_json($_);for(split /\./,$ENV{FIELD}){ $o=ref($o) eq "ARRAY"?$o->[$_]:$o->{$_} } print $o//""'; }
job(){
 for i in $(seq 300);do
  status=$(ctl root '{"Action":"status","Account":"alice"}')
  current=$(printf %s "$status"|field State.Jobs.0.State)
  if [[ "$current" = "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]];then echo "got $current expected $1";tail -6 /lab/server.log;exit 1;fi
  sleep .2
 done
 exit 1
}
pause(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
policy(){ ctl root "{\"Action\":\"policy\",\"Account\":\"alice\",\"DatabaseRecovery\":true,\"MySQLUsers\":$1}" >/dev/null; }
grant(){
 local approval
 approval=$(ctl root '{"Action":"resellerPermissions","Account":"alice"}'|field Reseller.Approval)
 ctl root "$(printf '{"Action":"saveReseller","Account":"alice","Target":"partner","Approval":"%s","Rules":%s}' "$approval" "$1")" >/dev/null
}
privs(){ sql -e "SELECT PRIVILEGE_TYPE FROM information_schema.SCHEMA_PRIVILEGES WHERE REPLACE(TABLE_SCHEMA,CHAR(92),'')='$2' AND GRANTEE=CONCAT(QUOTE('$1'),'@',QUOTE('localhost')) ORDER BY PRIVILEGE_TYPE"|paste -sd, -; }
review(){
 ctl "$1" "$(printf '{"Action":"dbUserReview","Account":"alice","Engine":"mysql","ID":"%s","Target":"%s"}' "$point" "$2")"
}
request(){
 local stamp
 stamp=$(review "$1" "$2"|field DBReview.Revision)
 printf '{"Action":"restoreDBUser","Account":"alice","Engine":"mysql","ID":"%s","Target":"%s","DBUser":{"Confirm":true,"Revision":"%s","Targets":%s,"Replace":%s}}' "$point" "$2" "$stamp" "$3" "$4"
}
undo(){ printf '{"Action":"undoDBUser","Account":"alice","ID":"%s"}' "$(printf %s "$status"|field State.Jobs.0.ID)"; }
list(){ printf '{"Action":"databaseUsers","Account":"alice","Engine":"mysql","ID":"%s"}' "$point"; }
start
policy false
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
job Completed
point=$(printf %s "$status"|field State.Points.0.ID)
if [[ ${TEST_DATABASE_SWITCH:-0} = 1 ]];then source /tests/database-switch.sh mysql;exit;fi
ctl root "$(list)"|grep -q alice_reader
deny ctl alice "$(list)"
deny ctl partner "$(list)"
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Logins","Scope":{"Parts":["mysqlUsers"]}}}' |field State.Plans.0.ID)
capture=$(printf '{"Action":"backup","Account":"alice","PlanID":"%s"}' "$plan")
ctl root "$capture" >/dev/null
job Completed
point=$(printf %s "$status"|field State.Points.0.ID)
userpoint=$point
test -e /lab/skipped
copy=$(thebackup recover alice "$point")
test "$(find "$copy" -type f -printf '%P\n')" = thebackup-mysql-users.json
test "$(stat -c '%U:%a' "$copy/thebackup-mysql-users.json")" = root:600
if grep -Eiq 'password|private native|bob_|hash|authentication' "$copy/thebackup-mysql-users.json";then exit 1;fi
if ctl alice '{"Action":"status","Account":"alice"}'|grep -q "$point";then exit 1;fi
for marker in invalid-grant inconsistent;do
 touch "/lab/$marker"
 ctl root "$capture" >/dev/null
 job Failed
 test "$(printf %s "$status"|field State.Points.0.ID)" = "$point"
 rm "/lab/$marker"
done
policy true
ctl alice "$(list)"|perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{DBUsers};
 die unless $d->{alice_empty} && @{$d->{alice_writer}{alice_live}}==2 && !exists $d->{bob_reader};'
single=$(printf '{"Action":"databaseUsers","Account":"alice","Engine":"mysql","ID":"%s","Target":"alice_reader"}' "$point")
ctl alice "$single" |perl -MJSON::PP -0777 -ne 'my $d=decode_json($_)->{DBUsers};die unless keys(%$d)==1 && $d->{alice_reader}{alice_live}[0] eq "SELECT";'
deny ctl alice "$(printf '%s' "$single"|sed 's/alice_reader/bob_reader/')"
deny ctl bob "$(list)"
deny review alice bob_reader
touch /lab/disabled
deny ctl alice "$(list)"
rm /lab/disabled
grant '{"mysqlUsers":"allow","browse":"deny"}'
ctl partner "$(list)"|grep -q alice_writer
grant '{}'
deny ctl partner "$(list)"
echo 'PASS: encrypted user-only point, no raw SQL or secrets, malformed grants rejected, independent grants, feature and tenant isolation'
sql -e "DROP USER 'alice_reader'@'localhost', 'alice_empty'@'localhost', 'alice_uncertain'@'localhost';"
sql -e "REVOKE ALL PRIVILEGES, GRANT OPTION FROM 'alice_writer'@'localhost';"
sql <<'SQL'
GRANT UPDATE ON `alice\_live`.* TO 'alice_writer'@'localhost';
SQL
# Browser fixture ready
target='{"alice_live":"alice_live"}'
deny ctl alice "$(request alice alice_reader '{"alice_live":"bob_live"}' false)"
deny ctl alice "$(request alice alice_reader '{"alice_live":"alice_sandbox"}' false)"
pause true
ctl alice "$(request alice alice_reader "$target" false)" >/dev/null
job Queued
deny policy false
touch /lab/disabled
pause false
job Failed
rm /lab/disabled
test "$(sql -e "SELECT COUNT(*) FROM mysql.user WHERE User='alice_reader'")" = 0
policy true
ctl alice "$(request alice alice_reader "$target" false)" >/dev/null
job Completed
[[ $status = *'"DBCreated":true'* ]]
test "$(privs alice_reader alice_live)" = SELECT
deny mariadb -ualice_reader --skip-password -e 'SELECT 1'
sql -e "ALTER USER 'alice_reader'@'localhost' IDENTIFIED BY '';"
test "$(mariadb -N -ualice_reader -e 'SELECT title FROM alice_live.inventory')" = saved
deny mariadb -ualice_reader -e 'SELECT id FROM bob_live.inventory'
deny mariadb -ualice_reader -e 'DELETE FROM alice_live.inventory'
rollback=$(undo)
preview=$(printf %s "$rollback"|sed s/undoDBUser/dbUserUndoReview/)
deny ctl partner "$preview"
ctl alice "$preview" |perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{DBUndo};die unless @$d==1 && $d->[0]{Before}[0] eq "SELECT" && !$d->[0]{After};'
receipt=$(find /var/lib/thebackup -name "dbundo-$(printf %s "$status"|field State.Jobs.0.ID)" -print -quit)
test "$(stat -c '%U:%a' "$receipt")" = root:600
if grep -qE 'alice_live|SELECT|alice_reader' "$receipt";then exit 1;fi
deny ctl partner "$rollback"
stop
start
ctl alice "$rollback" >/dev/null
job Completed
deny ctl alice "$rollback"
deny mariadb -ualice_reader -e 'SELECT title FROM alice_live.inventory'
test "$(sql -e "SELECT COUNT(*) FROM mysql.user WHERE User='alice_reader'")" = 1
ctl alice "$(request alice alice_empty '{}' false)" >/dev/null
job Completed
test -z "$(privs alice_empty alice_live)"
echo 'PASS: missing login recreated with a fresh credential, real SELECT, denied DELETE and neighbour access, undo survived restart and retained the login'
stale=$(request alice alice_writer "$target" false)
sql <<'SQL'
GRANT DELETE ON `alice\_live`.* TO 'alice_writer'@'localhost';
SQL
deny ctl alice "$stale"
touch /lab/lost-ack
ctl alice "$(request alice alice_writer "$target" false)" >/dev/null
job Completed
rm /lab/lost-ack
test "$(privs alice_writer alice_live)" = DELETE,INSERT,SELECT,UPDATE
ctl alice "$(request alice alice_writer "$target" true)" >/dev/null
job Completed
test "$(privs alice_writer alice_live)" = INSERT,SELECT
rollback=$(undo)
sql <<'SQL'
GRANT DELETE ON `alice\_live`.* TO 'alice_writer'@'localhost';
SQL
ctl alice "$rollback" >/dev/null
job Conflict
test "$(privs alice_writer alice_live)" = DELETE,INSERT,SELECT
touch /lab/ambiguous-create
ctl alice "$(request alice alice_uncertain "$target" false)" >/dev/null
job Partial
rm /lab/ambiguous-create
[[ $status == *'"Unconfirmed":true'* ]]
test -z "$(privs alice_uncertain alice_live)"
touch /lab/reject-second
ctl alice "$(request alice alice_writer '{"alice_live":"alice_live","alice_sandbox":"alice_sandbox"}' true)" >/dev/null
job Partial
rm /lab/reject-second
test "$(privs alice_writer alice_live)" = INSERT,SELECT
test -z "$(privs alice_writer alice_sandbox)"
ctl alice "$(undo)" >/dev/null
job Completed
test "$(privs alice_writer alice_live)" = DELETE,INSERT,SELECT
test "$(privs bob_reader bob_live)" = SELECT
test "$(sql -e 'SELECT title FROM alice_live.inventory')" = saved
echo 'PASS: merge and explicit replacement, stale review, ambiguous create, lost grant acknowledgement, partial recovery and guarded undo'
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"One store","Scope":{"Parts":["mysql","mysqlUsers"],"MySQL":{"Mode":"only","Names":["alice_live"]}}}}' |field State.Plans.1.ID)
ctl root "$(printf '{"Action":"backup","Account":"alice","PlanID":"%s"}' "$plan")" >/dev/null
job Completed
point=$(printf %s "$status"|field State.Points.0.ID)
copy=$(thebackup recover alice "$point")
test "$(find "$copy" -type f -printf '%P\n'|sort)" = $'mysql/alice_live.sql\nthebackup-mysql-users.json'
if grep -Eq 'alice_sandbox|alice_limited|alice_reader|bob_|password' "$copy/thebackup-mysql-users.json";then exit 1;fi
ctl alice "$(printf '{"Action":"restoreDatabase","Account":"alice","ID":"%s","Path":"mysql/alice_live.sql"}' "$point")" >/dev/null
job Completed
newdb=$(printf %s "$status"|field State.Jobs.0.Result)
[[ $newdb =~ ^alice_tb[a-f0-9]{12}$ ]]
toCopy=$(printf '{"alice_live":"%s"}' "$newdb")
ctl alice "$(request alice alice_writer "$toCopy" false)" >/dev/null
job Completed
test "$(privs alice_writer "$newdb")" = DELETE,INSERT,SELECT
test "$(mariadb -N -ualice_writer -e "SELECT title FROM $newdb.inventory")" = saved
deny mariadb -ualice_writer -e 'SELECT id FROM bob_live.inventory'
if ctl partner '{"Action":"status","Account":"alice"}'|grep -Eq 'alice_writer|DBUndoHash|DBCreated|DBGrants|alice_reader';then exit 1;fi
if grep -q -R -E 'Tb8![a-f0-9]{32}' /var/lib/thebackup/*/state.json /lab/server.log;then exit 1;fi
echo 'PASS: selected database and user recovery, filtered-out grants absent, verified restored-copy mapping and redacted activity'

# A suspended queue must never revive old authority.
point=$userpoint
grant '{"mysqlUsers":"allow","browse":"deny"}'
pause true
ctl partner "$(request partner alice_reader "$target" false)" >/dev/null
job Queued
grant '{}'
job Cancelled
pause false
test -z "$(privs alice_reader alice_live)"
ctl root '{"Action":"saveCondition","Condition":{"Text":"Review the selected access."}}' >/dev/null
acceptGrant(){
 local review
 if review=$(ctl alice "$1" 2>/lab/err);then exit 1;fi
 grep -q '^428 ' /lab/err
 printf %s "$review"|REQUEST="$1" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);die unless @{$d->{Items}}==1;
 my $q=decode_json($ENV{REQUEST});
 $q->{Acceptance}={Ticket=>$d->{Ticket},Accepted=>[$d->{Items}[0]{ID}]};
 print encode_json($q);'
}
reviewed=$(acceptGrant "$(request alice alice_reader "$target" false)")
deny ctl partner "$reviewed"
ctl alice "$reviewed" >/dev/null
job Completed
test "$(privs alice_reader alice_live)" = SELECT
rollback=$(undo)
deny ctl alice "$rollback"
ctl alice "$(acceptGrant "$rollback")" >/dev/null
job Completed
test -z "$(privs alice_reader alice_live)"
test "$(privs bob_reader bob_live)" = SELECT
echo 'PASS: reseller revocation cancelled queued work, grant restore and undo required separate acknowledgements'

if [[ "${TEST_PERFORMANCE:-0}" != 1 ]];then exit 0;fi
for i in $(seq 1 200);do
 name=$(printf 'alice_t%014x' "$i")
 printf "CREATE USER '%s'@'localhost';\nGRANT SELECT ON alice_live.* TO '%s'@'localhost';\n" "$name" "$name"
done|sql
before=$(date +%s%3N)
ctl root "$capture" >/dev/null
job Completed
elapsed=$(( $(date +%s%3N)-before ))
point=$(printf %s "$status"|field State.Points.0.ID)
before=$(date +%s%3N)
ctl root "$(list)" >/tmp/recovered.json
list_ms=$(( $(date +%s%3N)-before ))
perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{DBUsers};
 die unless keys(%$d)==205 && !exists($d->{bob_reader});
 for my $i (1..200){ my $u=sprintf("alice_t%014x",$i);die unless $d->{$u}{alice_live}[0] eq "SELECT" && keys(%{$d->{$u}})==1; }
' /tmp/recovered.json
before=$(date +%s%3N)
review root alice_writer|perl -MJSON::PP -0777 -ne 'die unless decode_json($_)->{DBReview}{Current}{alice_live}[0] eq "DELETE"'
review_ms=$(( $(date +%s%3N)-before ))
echo "PASS: 205 logins, no foreign users. Capture: $elapsed ms. Inventory: $list_ms ms. Selected grant review: $review_ms ms."
