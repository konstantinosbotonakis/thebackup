#!/bin/bash
# Called only by the two isolated database fixtures, after a real capture.
set -Eeuo pipefail
test -e /.dockerenv
engine=$1
if [[ $engine = mysql ]];then
 test -f /lab/isolated
 db=alice_live
 src=mysql/alice_live.sql
 flags='"DatabaseRecovery":true'
 extra='"MySQLReplace":true'
 table=inventory
 disabled=/lab/disabled
 # One table in the other format, because a shop can have both.
 mixed=' ENGINE=MyISAM'
 if [[ $TEST_TABLES = MyISAM ]];then mixed=' ENGINE=InnoDB';fi
 # MariaDB takes back a move that a crash cut short. MySQL does so only for InnoDB.
 one_by_one=1
 if [[ $(sql -e 'SELECT VERSION()') = *MariaDB* ]];then one_by_one=;fi
 runsql(){ sql "$1" -e "$2"; }
 neighbour(){ test "$(runsql bob_live 'SELECT id FROM inventory')" = 22; }
 grantcheck(){ test "$(privs alice_reader alice_live)" = SELECT; test -z "$(privs alice_reader "$copy")"; }
else
 test "$engine" = postgres
 test -f /tmp/pg-lab/PG_VERSION
 db=alice_shop
 src=psql/alice_shop.tar
 flags='"PostgresRecovery":true'
 extra='"PostgresReplace":true'
 table=stock
 disabled=/tmp/pg-feature-off
 mixed=
 runsql(){ su-exec alice psql -X -v ON_ERROR_STOP=1 -At "$1" -c "$2"; }
 pg postgres -c 'CREATE ROLE alice_reader LOGIN; GRANT CONNECT,CREATE ON DATABASE alice_shop TO alice_reader;'
 neighbour(){ test "$(pg bob_store -c 'SELECT id FROM stock')" = 2; }
 grantcheck(){ test "$(pg postgres -c "SELECT has_database_privilege('alice_reader','alice_shop','CREATE') AND NOT has_database_privilege('alice_reader','$copy','CREATE')")" = t; }
 job(){ waitjob "$1"; }
 deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at ${BASH_LINENO[0]}";exit 1;fi; }
 field(){ FIELD=$1 perl -MJSON::PP -0777 -ne 'my $o=decode_json($_);for(split /\./,$ENV{FIELD}){ $o=ref($o) eq "ARRAY"?$o->[$_]:$o->{$_} } print $o//""'; }
 pause(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
 grant(){
  local approval
  approval=$(ctl root '{"Action":"resellerPermissions","Account":"alice"}' |field Reseller.Approval)
  ctl root "$(printf '{"Action":"saveReseller","Account":"alice","Target":"partner","Approval":"%s","Rules":%s}' "$approval" "$1")" >/dev/null
 }
 stop(){ kill "$worker";wait "$worker";unset worker; }
 start(){
  thebackup serve 2>>/tmp/switch-log &
  worker=$!
  for i in $(seq 100);do if ctl root '{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
  exit 1
 }
fi
trap 'echo "database switch assertion failed at line $LINENO";if [[ -f /lab/server.log ]];then tail -4 /lab/server.log;fi' ERR
value(){ ctl alice '{"Action":"status","Account":"alice"}'|field State.Jobs.0."$1"; }
live(){ runsql "$1" "SELECT title FROM $table WHERE id=1"; }
modify(){ runsql "$1" "UPDATE $table SET title='$2' WHERE id=1" >/dev/null; }
review(){
 local action=databaseSwapReview
 if test "$2" = true;then action=databaseUndoReview;fi
 printf '{"Action":"%s","Account":"alice","ID":"%s"}' "$action" "$1"
}
request_switch(){
 local action=restoreDatabaseInPlace rev
 if test "$3" = true;then action=undoDatabase;fi
 rev=$(ctl "$1" "$(review "$2" "$3")"|field Swap.Revision)
 test "${#rev}" = 64
 printf '{"Action":"%s","Account":"alice","ID":"%s","Confirmation":"%s","Approval":"%s","Overwrite":true}' "$action" "$2" "$db" "$rev"
}
prepare=$(printf '{"Action":"restoreDatabase","PrepareSwap":true,"Account":"alice","ID":"%s","Path":"%s"}' "$point" "$src")
modify "$db" live
if [[ ${TEST_PERFORMANCE:-0} = 1 ]];then
 if [[ $engine = mysql ]];then
  runsql "$db" "INSERT INTO inventory WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM n WHERE i<999) SELECT a.i*1000+b.i+2,'keep' FROM n a JOIN n b ON a.i<100"
 else
  runsql "$db" "INSERT INTO stock SELECT g,'keep' FROM generate_series(2,100001) g" >/dev/null
 fi
fi
runsql "$db" "CREATE TABLE only_live(id int)$mixed;INSERT INTO only_live VALUES(42);" >/dev/null
ctl root "$(printf '{"Action":"policy","Account":"alice",%s}' "$flags")" >/dev/null
deny ctl alice "$prepare"
deny ctl partner "$prepare"
deny ctl bob "$prepare"
deny ctl root "$(printf '{"Action":"policy","Account":"alice",%s}' "$extra")"
ctl root "$(printf '{"Action":"policy","Account":"alice",%s,%s}' "$flags" "$extra")" >/dev/null
if test "$engine" = mysql;then
 # The reason comes before the restore spends time and a database on a copy.
 runsql "$db" 'CREATE VIEW active_items AS SELECT * FROM inventory'
 ctl alice "$prepare" >/dev/null
 job Failed
 [[ $(value Problem) = *'ordinary InnoDB and MyISAM tables'* ]]
 test -z "$(value Result)"
 runsql "$db" 'DROP VIEW active_items'
fi
ctl alice "$prepare" >/dev/null
job Completed
stage=$(value ID)
copy=$(value Result)
[[ $copy =~ ^alice_tb[a-f0-9]{12}$ ]]
test "$(live "$copy")" = saved
test "$(live "$db")" = live
test "$(value CanSwap)" = 1
if [[ $status = *DBStamp* ]];then exit 1;fi
grantcheck
neighbour
# Browser fixture ready
deny ctl root "$(review "$stage" false)"
deny ctl partner "$(review "$stage" false)"
deny ctl bob "$(review "$stage" false)"
ctl alice "$(review "$stage" false)"|DB=$db COPY=$copy ONE_BY_ONE=${one_by_one:-} perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Swap};die unless !$d->{OneByOne} == !$ENV{ONE_BY_ONE} && $d->{CurrentTables}==2 && $d->{RestoredTables}==1 && $d->{Live} eq $ENV{DB} && $d->{Copy} eq $ENV{COPY} && $d->{OnlyCurrent}[0]=~/only_live/;'
switch=$(request_switch alice "$stage" false)
deny ctl alice "$(printf '%s' "$switch"|sed "s/$db/bob_live/")"
deny ctl alice "$(printf '%s' "$switch"|sed 's/"Overwrite":true/"Overwrite":false/')"
touch "$disabled"
deny ctl alice "$(review "$stage" false)"
rm "$disabled"
if test "$engine" = mysql;then
 touch /lab/remote
 deny ctl alice "$(review "$stage" false)"
 rm /lab/remote
fi
modify "$copy" changed
if ctl alice "$(review "$stage" false)" >/tmp/copy-error 2>/dev/null;then exit 1;fi
grep -q 'prepared copy has changed' /tmp/copy-error
modify "$copy" saved
if test "$engine" = mysql;then
 runsql "$db" 'CREATE VIEW active_items AS SELECT * FROM inventory'
 deny ctl alice "$(review "$stage" false)"
 runsql "$db" 'DROP VIEW active_items'
 runsql "$db" 'CREATE TABLE parts(id int) ENGINE=InnoDB PARTITION BY HASH(id) PARTITIONS 2'
 deny ctl alice "$(review "$stage" false)"
 runsql "$db" 'DROP TABLE parts;CREATE TABLE plain(id int) ENGINE=MEMORY'
 deny ctl alice "$(review "$stage" false)"
 runsql "$db" 'DROP TABLE plain;CREATE TABLE tbswap1a2b3c4d0_plain(id int)'
 deny ctl alice "$(review "$stage" false)"
 runsql "$db" 'DROP TABLE tbswap1a2b3c4d0_plain'
 # A foreign key here, and one of another database that points here. MyISAM has
 # none.
 if [[ $TEST_TABLES = InnoDB ]];then
  for kids in "$db.kids" bob_live.kids;do
   sql -e "CREATE TABLE $kids(id int,FOREIGN KEY(id) REFERENCES $db.inventory(id))"
   deny ctl alice "$(review "$stage" false)"
   sql -e "DROP TABLE $kids"
  done
 fi
 # The server decides how patterns in the grant tables are read.
 defaults=$(sql -e 'SELECT @@GLOBAL.sql_mode')
 for mode in "$defaults" NO_BACKSLASH_ESCAPES;do
  sql -e "SET GLOBAL sql_mode='$mode'"
  sql -e "GRANT SELECT ON \`${copy//_/\\_}\`.* TO 'alice_limited'@'localhost'"
  deny ctl alice "$(review "$stage" false)"
  sql -e "REVOKE SELECT ON \`${copy//_/\\_}\`.* FROM 'alice_limited'@'localhost'"
 done
 sql -e "SET GLOBAL sql_mode='$defaults'"
 hold='SELECT SLEEP(4)'
else
 pg postgres -c "GRANT CREATE ON DATABASE $copy TO alice_reader"
 deny ctl alice "$(review "$stage" false)"
 pg postgres -c "REVOKE CREATE ON DATABASE $copy FROM alice_reader"
 hold='SELECT pg_sleep(4)'
fi
busy="$db" reason='Pause application traffic' code=409
if test "$engine" = mysql;then busy=$copy reason='Another program uses the second database' code=400;fi
runsql "$busy" "$hold" >/dev/null &
session=$!
sleep .3
if ctl alice "$(review "$stage" false)" >/tmp/session-error 2>/tmp/session-code;then exit 1;fi
grep -q "^$code " /tmp/session-code
grep -q "$reason" /tmp/session-error
wait "$session"
echo "PASS: $engine modified staging copy, unsafe schema or grants and active connection refused"
pause true
ctl alice "$switch" >/dev/null
modify "$db" newer
if test "$engine" = mysql;then runsql "$db" 'CREATE TABLE unreviewed(id int)';fi
pause false
job Conflict
if test "$engine" = mysql;then runsql "$db" 'DROP TABLE unreviewed';fi
test "$(live "$db")" = newer
test "$(live "$copy")" = saved
neighbour
echo "PASS: $engine actor and target binding, separate grants, disabled feature, stale live edit and sibling isolation"
if test "$engine" = mysql;then
 source /tests/database-live.sh
 if [[ $TEST_TABLES = MyISAM ]];then source /tests/database-myisam.sh;fi
else source /tests/postgres-busy.sh;fi
before=$(date +%s%3N)
switch=$(request_switch alice "$stage" false)
ctl alice "$switch" >/dev/null
job Completed
if [[ ${TEST_PERFORMANCE:-0} = 1 ]];then
 echo "PASS: $engine review, exchange and verification of 100001 live rows in $(( $(date +%s%3N)-before )) ms"
 test "$(runsql "$copy" "SELECT count(*) FROM $table")" = 100001
fi
applied=$(value ID)
test "$(value CanUndo)" = 1
test "$(live "$db")" = saved
test "$(live "$copy")" = newer
test "$(runsql "$copy" 'SELECT id FROM only_live')" = 42
grantcheck
neighbour
deny ctl alice "$switch"
stop
start
# PostgreSQL needs both databases as they were. On MySQL only the previous data
# has to be intact, because the website goes on writing.
edited=$db was=saved
if test "$engine" = mysql;then edited=$copy was=newer;fi
modify "$edited" edited
if ctl alice "$(review "$applied" true)" >/tmp/undo-error 2>/dev/null;then exit 1;fi
grep -q 'Automatic undo is unavailable' /tmp/undo-error
modify "$edited" "$was"
undo=$(request_switch alice "$applied" true)
deny ctl partner "$undo"
deny ctl root "$undo"
ctl alice "$undo" >/dev/null
job Completed
test "$(live "$db")" = newer
test "$(live "$copy")" = saved
test "$(runsql "$db" 'SELECT id FROM only_live')" = 42
grantcheck
neighbour
deny ctl alice "$undo"
deny ctl alice "$switch"
echo "PASS: $engine live switch and undo after restart, extra table retained, access preserved, replay denied"
grant "$(printf '{"%sRestore":"allow","%sReplace":"allow","%sDownload":"deny"}' "$engine" "$engine" "$engine")"
ctl partner "$prepare" >/dev/null
job Completed
partnerstage=$(printf %s "$status"|field State.Jobs.0.ID)
partnercopy=$(printf %s "$status"|field State.Jobs.0.Result)
test "$(live "$partnercopy")" = saved
test "$(ctl partner '{"Action":"status","Account":"alice"}'|field State.Jobs.0.CanSwap)" = 1
if ctl alice '{"Action":"status","Account":"alice"}'|grep -q "$partnercopy";then exit 1;fi
deny ctl alice "$(review "$partnerstage" false)"
partnerrequest=$(request_switch partner "$partnerstage" false)
pause true
ctl partner "$partnerrequest" >/dev/null
job Queued
grant '{}'
job Cancelled
pause false
grant "$(printf '{"%sRestore":"allow","%sReplace":"allow"}' "$engine" "$engine")"
deny ctl partner "$partnerrequest"
deny ctl partner "$(review "$partnerstage" false)"
test "$(live "$db")" = newer
test "$(live "$partnercopy")" = saved
if [[ ${TEST_PERFORMANCE:-0} = 1 ]];then test "$(runsql "$db" "SELECT count(*) FROM $table")" = 100001;fi
grantcheck
neighbour
echo "PASS: $engine reseller grant revoked while queued, prior authority invalid after regrant"

# Hold the synthetic API response after the database operation commits.
# The daemon must not replay a switch it never finished verifying.
ctl root "$prepare" >/dev/null
job Completed
stage=$(printf %s "$status"|field State.Jobs.0.ID)
copy=$(printf %s "$status"|field State.Jobs.0.Result)
switch=$(request_switch root "$stage" false)
api=/usr/local/cpanel/bin/whmapi1
test -e /.dockerenv
test ! -e "$api-lab"
mv "$api" "$api-lab"
cat >"$api" <<'WRAPPER'
#!/bin/bash
set -eu
if ! test -e /tmp/committed && perl -MJSON::PP -0777 -ne 'exit (decode_json($_)->{Jobs}[0]{Stage} eq "applyDatabase" ? 0 : 1)' /var/lib/thebackup/*/state.json;then
 touch /tmp/committed
 sleep 30
 exit 1
fi
exec /usr/local/cpanel/bin/whmapi1-lab "$@"
WRAPPER
chmod 755 "$api"
ctl root "$switch" >/dev/null
for i in $(seq 300);do if test -f /tmp/committed;then break;fi;sleep .1;done
test -f /tmp/committed
test "$(live "$db")" = saved
test "$(live "$copy")" = newer
job Running
id=$(printf %s "$status"|field State.Jobs.0.ID)
deny ctl root "$(printf '{"Account":"alice","Action":"cancel","ID":"%s"}' "$id")"
if test "$engine" = mysql;then daemon=$pid;unset pid;else daemon=$worker;unset worker;fi
kill -KILL "$daemon"
wait "$daemon" || test "$?" = 137
start
job Interrupted
test "$(printf %s "$status"|field State.Jobs.0.Unconfirmed)" = 1
deny ctl root "$switch"
deny ctl root "$(review "$id" true)"
deny ctl root "$(printf '{"Account":"alice","Action":"retryNow","ID":"%s"}' "$id")"
test "$(live "$db")" = saved
test "$(live "$copy")" = newer
grantcheck
neighbour
echo "PASS: $engine service loss after commit preserved both databases, blocked cancellation, replay and blind undo"
