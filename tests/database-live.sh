#!/bin/bash
# Sourced by database-switch.sh. A website that never stops: one connection adds
# orders, four empty a cache table each without pause, one runs slow reports. Every
# order that the database accepted must end up in exactly one of the databases.
runsql "$db" "CREATE TABLE orders(id int AUTO_INCREMENT PRIMARY KEY,ref int UNIQUE);CREATE TABLE cache1(id int);CREATE TABLE cache2(id int);CREATE TABLE cache3(id int);CREATE TABLE cache4(id int);"
# One record larger than what a dump client accepts by default.
sql -e 'SET GLOBAL max_allowed_packet=67108864'
runsql "$db" "CREATE TABLE photos(id int PRIMARY KEY,photo longblob);INSERT INTO photos VALUES(1,REPEAT(CHAR(0),30000000));"
orders=/tmp/orders-accepted
rm -f /tmp/website-stop;: >"$orders"
website(){
 local n=$1
 while ! test -e /tmp/website-stop;do
  # The restored database has no orders table. A shop fails there too.
  seq $((n+1)) $((n+40)) | sed 's/.*/INSERT INTO orders(ref) VALUES(&);SELECT &;DO SLEEP(.002);/' |
   sql --unbuffered "$db" >>"$orders" 2>/dev/null || sleep .05
  n=$((n+40))
 done
}
caches(){
 while ! test -e /tmp/website-stop;do
  for _ in {1..50};do echo "INSERT INTO $1 VALUES(1);TRUNCATE $1;";done | sql "$db" 2>/dev/null || sleep .05
 done
}
reports(){ while ! test -e /tmp/website-stop;do runsql "$db" 'SELECT COUNT(*),SLEEP(.4) FROM inventory' >/dev/null 2>&1||:;sleep .1;done; }
count(){ runsql "$1" 'SELECT COUNT(*) FROM orders' 2>/dev/null||echo 0; }
shop=()
website 0 & shop+=($!)
reports & shop+=($!)
for n in {1..4};do caches "cache$n" & shop+=($!);done
sleep 1
test "$(count "$db")" -gt 5
# MySQL 8 lists a table without its number for a moment while a website empties
# it. A review must not call the database unsuitable because of that.
for _ in {1..12};do test "$(ctl alice "$(review "$stage" false)"|field Swap.Live)" = "$db";done
echo 'PASS: mysql reviews stay correct while the website empties a table without pause'
switch=$(request_switch alice "$stage" false)
ctl alice "$switch" >/dev/null
job Completed
applied=$(value ID)
test "$(value CanUndo)" = 1
test "$(live "$db")" = saved
test "$(live "$copy")" = newer
kept=$(count "$copy")
test "$kept" -gt 5
# The previous data stands still while the website goes on.
sleep 1
test "$(count "$copy")" = "$kept"
undo=$(request_switch alice "$applied" true)
ctl alice "$undo" >/dev/null
job Completed
test "$(live "$db")" = newer
test "$(live "$copy")" = saved
sleep 1
test "$(count "$db")" -gt "$kept"
touch /tmp/website-stop
wait "${shop[@]}"||:
runsql "$db" 'SELECT ref FROM orders ORDER BY ref' >/tmp/orders-live
sort -n "$orders" >/tmp/orders-known
missing=$(comm -23 <(sort /tmp/orders-known) <(sort /tmp/orders-live)|wc -l)
test "$missing" = 0
grantcheck
neighbour
test "$(runsql "$db" 'SELECT LENGTH(photo) FROM photos')" = 30000000
echo "PASS: mysql replaced and undone under a working website, $(wc -l <"$orders") accepted orders all kept"
# hold SECONDS starts a report that keeps its table for that long.
hold(){
 runsql "$db" "SELECT COUNT(*),SLEEP($1) FROM inventory" >/dev/null 2>&1 &
 slow=$!
 sleep .5
}
kill_query(){ sql -e "SELECT CONCAT('KILL ',ID,';') FROM information_schema.PROCESSLIST WHERE INFO LIKE '%SLEEP($1)%' AND ID<>CONNECTION_ID()"|sql; }
restage(){
 ctl alice "$prepare" >/dev/null
 job Completed
 stage=$(value ID)
 copy=$(value Result)
}
# Reading a large copy outlasts a review. The review must still answer, and the
# job reads the copy in full.
restage
sql -e "LOCK TABLES $copy.inventory WRITE;DO SLEEP(300)" >/dev/null 2>&1 &
locked=$!
sleep .5
switch=$(request_switch alice "$stage" false)
kill_query 300
wait "$locked"||:
modify "$copy" changed
ctl alice "$switch" >/dev/null
job Conflict
test "$(live "$db")" = newer
modify "$copy" saved
echo 'PASS: mysql review of a copy that takes long to read, changes in it still found by the job'
hold 20
ctl alice "$switch" >/dev/null
job Completed
applied=$(value ID)
wait "$slow"
test "$(live "$db")" = saved
ctl alice "$(request_switch alice "$applied" true)" >/dev/null
job Completed
test "$(live "$db")" = newer
echo 'PASS: mysql waits for a report of twenty seconds and then replaces the database'
# A report that never ends: the website keeps its database.
restage
switch=$(request_switch alice "$stage" false)
hold 100
ctl alice "$switch" >/dev/null
job Failed
[[ $(value Problem) = *'nothing changed'* ]]
test "$(live "$db")" = newer
test "$(live "$copy")" = saved
kill_query 100
wait "$slow"||:
runsql "$db" 'DROP TABLE orders,photos,cache1,cache2,cache3,cache4'
echo 'PASS: mysql gives up without a change while a query holds the database'
