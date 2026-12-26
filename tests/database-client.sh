#!/bin/bash
set -euo pipefail
test -f /.dockerenv
test ! -e /tmp/db
mkdir -p /tmp/db /run/mysqld
chown mysql:mysql /tmp/db /run/mysqld
if command -v mariadbd >/dev/null; then
 mariadb-install-db --user=mysql --datadir=/tmp/db >/tmp/init.log 2>&1
 server=mariadbd
 db=mariadb
 dump=mariadb-dump
else
 mysqld --initialize-insecure --user=mysql --datadir=/tmp/db >/tmp/init.log 2>&1
 server=mysqld
 db=mysql
 dump=mysqldump
fi
"$server" --user=mysql --datadir=/tmp/db --skip-networking >/tmp/engine.log 2>&1 &
pid=$!
trap 'if kill -0 "$pid" 2>/dev/null; then kill "$pid"; wait "$pid";fi' EXIT
for n in $(seq 200); do
 if "$db" -u root -e 'SELECT 1' >/dev/null 2>&1; then break;fi
 if ! kill -0 "$pid"; then head -12 /tmp/engine.log; exit 1;fi
 sleep 0.1
done
export TEST_DATABASE_SECRET="$(head -c 36 /dev/urandom | base64)"
"$db" -u root <<SQL
CREATE DATABASE alice_live;
CREATE DATABASE bob_live;
CREATE DATABASE alice_sandbox;
USE alice_live;
CREATE TABLE inventory(id int PRIMARY KEY,name varchar(50));
CREATE TABLE settings(id int PRIMARY KEY);
INSERT INTO inventory VALUES (1,'desk'),(2,'chair');
CREATE USER 'alice_test'@'localhost' IDENTIFIED BY '$TEST_DATABASE_SECRET';
GRANT ALTER,CREATE,CREATE TEMPORARY TABLES,DELETE,DROP,INDEX,INSERT,LOCK TABLES,REFERENCES,SELECT,UPDATE ON alice_sandbox.* TO 'alice_test'@'localhost';
SQL
"$dump" -u root --skip-comments --single-transaction alice_live >/tmp/original.sql
"$db" -u root -e "UPDATE alice_live.inventory SET name='modified' WHERE id=1"
# The dump program stops at a damaged table and keeps what it wrote until then.
"$db" -u root -e "CREATE DATABASE worn;CREATE TABLE worn.a_customers(id int);INSERT INTO worn.a_customers VALUES(1);CREATE TABLE worn.orders(id int) ENGINE=MyISAM;INSERT INTO worn.orders VALUES(1),(2);CREATE TABLE worn.payments(id int);FLUSH TABLES"
truncate -s 3 /tmp/db/worn/orders.MYD
if "$dump" -u root worn >/tmp/cut.sql 2>/dev/null;then exit 1;fi
grep -q a_customers /tmp/cut.sql
"$db" -u root -e 'DROP DATABASE worn'
TEST_DATABASE_CLIENT=1 bash /tests/go.sh database TestSQLImport
test "$("$db" -u root -N -e 'SELECT name FROM alice_live.inventory WHERE id=1')" = modified
test "$("$db" -u root -N -e 'SHOW TABLES FROM bob_live')" = ''
echo 'PASS: original and sibling databases unchanged'
