#!/bin/bash
# Sourced by database-switch.sh. A website that never stops: one connection adds
# orders, one empties a cache table without pause, one runs slow reports. Every
# order that the database accepted must end up in exactly one of the databases.
runsql "$db" "CREATE TABLE orders(id int AUTO_INCREMENT PRIMARY KEY,ref int UNIQUE);CREATE TABLE cache(id int);"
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
  for _ in {1..50};do echo 'INSERT INTO cache VALUES(1);TRUNCATE cache;';done | sql "$db" 2>/dev/null || sleep .05
 done
}
reports(){ while ! test -e /tmp/website-stop;do runsql "$db" 'SELECT COUNT(*),SLEEP(.4) FROM inventory' >/dev/null 2>&1||:;sleep .1;done; }
count(){ runsql "$1" 'SELECT COUNT(*) FROM orders' 2>/dev/null||echo 0; }
website 0 & a=$!
caches & b=$!
reports & c=$!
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
wait "$a" "$b" "$c"||:
runsql "$db" 'SELECT ref FROM orders ORDER BY ref' >/tmp/orders-live
sort -n "$orders" >/tmp/orders-known
missing=$(comm -23 <(sort /tmp/orders-known) <(sort /tmp/orders-live)|wc -l)
test "$missing" = 0
grantcheck
neighbour
echo "PASS: mysql replaced and undone under a working website, $(wc -l <"$orders") accepted orders all kept"
# A report that never ends: the website keeps its database.
ctl alice "$prepare" >/dev/null
job Completed
stage=$(value ID)
copy=$(value Result)
switch=$(request_switch alice "$stage" false)
runsql "$db" 'SELECT COUNT(*),SLEEP(40) FROM inventory' >/dev/null 2>&1 &
slow=$!
sleep .5
ctl alice "$switch" >/dev/null
job Failed
[[ $(value Problem) = *'nothing changed'* ]]
test "$(live "$db")" = newer
test "$(live "$copy")" = saved
sql -e "SELECT CONCAT('KILL ',ID,';') FROM information_schema.PROCESSLIST WHERE INFO LIKE '%SLEEP(40)%' AND ID<>CONNECTION_ID()"|sql
wait "$slow"||:
runsql "$db" 'DROP TABLE orders,cache'
echo 'PASS: mysql gives up without a change while a query holds the database'
