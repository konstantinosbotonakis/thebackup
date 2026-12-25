#!/bin/bash
# Sourced by database-switch.sh. The server tidies up the live database, and a
# program connects again as soon as the restored one has taken its place.
runsql "$db" "CREATE TABLE crowd(id int) WITH (autovacuum_vacuum_threshold=1,autovacuum_vacuum_scale_factor=0,autovacuum_vacuum_cost_delay=100,autovacuum_vacuum_cost_limit=1);INSERT INTO crowd SELECT generate_series(1,100000);" >/dev/null
runsql "$db" 'DELETE FROM crowd WHERE id%2=0' >/dev/null
tidying(){ test "$(pg postgres -c "SELECT count(*) FROM pg_stat_activity WHERE datname='$db' AND query LIKE 'autovacuum: %crowd%'")" = 1; }
for i in {1..200};do if tidying;then break;fi;sleep .1;done
tidying
test "$(ctl alice "$(review "$stage" false)"|field Swap.Live)" = "$db"
switch=$(request_switch alice "$stage" false)
echo 'PASS: postgres review while the server tidies up the live database'
number=$(pg postgres -c "SELECT oid FROM pg_database WHERE datname='$db'")
(
 while test "$(pg postgres -c "SELECT oid FROM pg_database WHERE datname='$db'")" = "$number";do :;done
 runsql "$db" 'SELECT pg_sleep(60)' >/dev/null 2>&1
) &
program=$!
ctl alice "$switch" >/dev/null
job Completed
applied=$(value ID)
test "$(value CanUndo)" = 1
test "$(live "$db")" = saved
test "$(live "$copy")" = newer
test "$(pg postgres -c "SELECT count(*) FROM pg_stat_activity WHERE datname='$db' AND query LIKE '%pg_sleep(60)%'")" = 1
deny ctl alice "$(review "$applied" true)"
pg postgres -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='$db' AND usesysid IS NOT NULL" >/dev/null
wait "$program"||:
undo=$(request_switch alice "$applied" true)
ctl alice "$undo" >/dev/null
job Completed
test "$(live "$db")" = newer
runsql "$db" 'DROP TABLE crowd' >/dev/null
grantcheck
neighbour
ctl alice "$prepare" >/dev/null
job Completed
stage=$(value ID)
copy=$(value Result)
echo 'PASS: postgres replacement confirmed and undone although a program connected at once'
