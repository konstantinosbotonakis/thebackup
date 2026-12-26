#!/bin/bash
# Sourced by database-switch.sh on servers with MyISAM tables.
#
# A damaged table is a common reason to go back to a backup. It must not stop the
# replacement. Nobody can read it afterwards, so there is no undo.
damage(){
 runsql "$1" 'FLUSH TABLES'
 echo "$1/inventory" >/run/mysqld/damage
 while test -e /run/mysqld/damage;do sleep .1;done
}
restage
damage "$copy"
if ctl alice "$(review "$stage" false)" >/tmp/damage-error 2>/tmp/damage-code;then exit 1;fi
grep -q '^400 ' /tmp/damage-code
grep -q 'cannot be exchanged safely' /tmp/damage-error
restage
switch=$(request_switch alice "$stage" false)
damage "$db"
deny runsql "$db" 'SELECT * FROM inventory'
ctl alice "$switch" >/dev/null
job Completed
test "$(live "$db")" = saved
test "$(value CanUndo)" != 1
test "$(runsql "$copy" 'SELECT id FROM only_live')" = 42
deny runsql "$copy" 'SELECT * FROM inventory'
deny ctl alice "$(review "$(value ID)" true)"
runsql "$db" "UPDATE inventory SET title='newer';CREATE TABLE only_live(id int)$mixed;INSERT INTO only_live VALUES(42)"
echo 'PASS: a damaged table does not stop the replacement, and no undo is offered'

# MySQL cannot take back a move that a crash cut short. This client ends the
# statement at half of its steps, which leaves the same picture.
restage
switch=$(request_switch alice "$stage" false)
client=/usr/bin/mariadb
mv "$client" "$client-lab"
cat >"$client" <<'WRAPPER'
#!/bin/bash
exec perl -0777 -e '
 my $in=<STDIN>;
 $in=~s{RENAME TABLE ([^\x27]*tbswap[^\x27]*)}{my @steps=split /, /,$1;"RENAME TABLE ".join(", ",@steps[0..$#steps/2])}e;
 open my $out,"|-","/usr/bin/mariadb-lab",@ARGV or die;
 print $out $in;close $out;exit($in=~/tbswap/?1:$?>>8)' -- "$@"
WRAPPER
chmod 755 "$client"
ctl alice "$switch" >/dev/null
job Partial
mv "$client-lab" "$client"
test "$(value Unconfirmed)" = 1
[[ $(value Problem) = *'could not be verified'* ]]
test "$(value CanUndo)" != 1
deny ctl alice "$switch"
deny ctl alice "$(review "$(value ID)" true)"
# Every table still exists, and the temporary name says which one it is.
names=$(sql -e "SELECT CONCAT(TABLE_SCHEMA,'.',TABLE_NAME) FROM information_schema.TABLES WHERE TABLE_SCHEMA IN ('$db','$copy') ORDER BY 1")
test "$(wc -l <<<"$names")" = 3
grep -qE "^$copy\.tbswap[0-9a-f]+_only_live$" <<<"$names"
for name in $names;do sql -e "SELECT * FROM $name";done >/tmp/kept
grep -q saved /tmp/kept
grep -q newer /tmp/kept
grep -qx 42 /tmp/kept
echo 'PASS: a move that stopped halfway is reported, never taken for a success, and loses no table'
sql -e "$(sql -e "SELECT CONCAT('DROP TABLE ',TABLE_SCHEMA,'.',TABLE_NAME,';') FROM information_schema.TABLES WHERE TABLE_SCHEMA IN ('$db','$copy')")"
runsql "$db" "CREATE TABLE inventory(id int PRIMARY KEY,title varchar(20));INSERT INTO inventory VALUES(1,'newer');CREATE TABLE only_live(id int)$mixed;INSERT INTO only_live VALUES(42)"
restage
