#!/bin/bash
# Host networking is disabled. Local peer authentication binds each role
# to a real Unix account and pg_restore runs as the synthetic account.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
test ! -e /tmp/pg-lab
mkdir -p /tmp/pg-lab /run/postgresql /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup
chown postgres:postgres /tmp/pg-lab /run/postgresql
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
su-exec postgres initdb -D /tmp/pg-lab --auth-local=peer --auth-host=reject --locale=C --encoding=UTF8 >/tmp/pg-init.log
su-exec postgres pg_ctl -D /tmp/pg-lab -o "-c listen_addresses='' -k /run/postgresql" -l /tmp/pg-lab/server.log start -w
trap 'if [[ -n ${worker:-} ]];then kill "$worker";wait "$worker";fi;su-exec postgres pg_ctl -D /tmp/pg-lab stop -m fast -w' EXIT
pg(){ su-exec postgres psql -X -v ON_ERROR_STOP=1 -At "$@"; }
pg postgres <<'SQL'
CREATE ROLE alice LOGIN;
CREATE ROLE bob LOGIN;
CREATE DATABASE alice_shop OWNER alice;
CREATE DATABASE alice_reports OWNER alice;
CREATE DATABASE bob_store OWNER bob;
SQL
su-exec alice psql -X -v ON_ERROR_STOP=1 alice_shop -c "CREATE TABLE stock(id integer PRIMARY KEY, title text); INSERT INTO stock VALUES(1,'saved');"
su-exec alice psql -X -v ON_ERROR_STOP=1 alice_reports -c 'CREATE TABLE history(id int);'
su-exec bob psql -X -v ON_ERROR_STOP=1 bob_store -c "CREATE TABLE stock(id int); INSERT INTO stock VALUES(2);"
cat >/usr/local/cpanel/bin/whmapi1 <<'PL'
#!/usr/bin/perl
use strict;
use JSON::PP;
die unless -e '/.dockerenv' && -e '/tmp/pg-lab/PG_VERSION' && join(' ',@ARGV) eq '--output=json --input=json uapi_cpanel';
my $input=decode_json(do { local $/; <STDIN> });
die unless $input->{'cpanel.user'} eq 'alice' && $input->{'cpanel.module'} eq 'Postgresql';
my $fn=$input->{'cpanel.function'};
my $result;
if($fn eq 'list_databases'){
 open my $cmd,'-|','/usr/local/bin/su-exec','postgres','/usr/local/bin/psql','-XAt','postgres','-c',q{SELECT json_agg(json_build_object('database',datname,'disk_usage',pg_database_size(datname))) FROM pg_database WHERE pg_get_userbyid(datdba)='alice'} or die;
 $result=decode_json(do {local $/;<$cmd>});
 close $cmd or die;
}elsif($fn eq 'get_restrictions'){
 $result={prefix=>'alice_',max_database_name_length=>63,max_username_length=>63};
}elsif($fn eq 'create_database'){
 die unless $input->{name}=~/^alice_tb[a-f0-9]{12}$/;
 system('/usr/local/bin/su-exec','postgres','/usr/local/bin/createdb','--owner=alice',$input->{name})==0 or die;
}else{die}
print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>1,errors=>undef,data=>$result}}});
PL
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -euo pipefail
test "${@: -2:1}" = alice
[[ " $* " == *' --dbbackup=all '* && " $* " == *' --skipmysql '* ]]
dest="${!#}/cpmove-alice"
mkdir -p "$dest"/{psql,mysql,homedir}
dbs=$(/usr/local/bin/su-exec postgres /usr/local/bin/psql -XAt postgres -c "SELECT datname FROM pg_database WHERE pg_get_userbyid(datdba)='alice'")
for db in $dbs;do
 [[ $db =~ ^alice_(shop|reports|tb[a-f0-9]{12})$ ]]
 if [[ -e /tmp/omit-new && $db = alice_tb* ]];then continue;fi
 /usr/local/bin/su-exec alice /usr/local/bin/pg_dump -F t "$db" >"$dest/psql/$db.tar"
 if test -f /tmp/gzip; then gzip "$dest/psql/$db.tar";fi
done
/usr/local/bin/su-exec bob /usr/local/bin/pg_dump -F t bob_store >"$dest/psql/bob_store.tar"
echo 'User metadata' >"$dest/psql/1psql_users.sql"
echo 'Account-wide grants' >"$dest/psql/psql_grants.sql"
echo 'Unrelated data' >"$dest/mysql/alice_sql.sql"
SCRIPT
chmod +x /usr/local/cpanel/{scripts/pkgacct,bin/whmapi1}
thebackup enrol alice /tmp/store-alice --reseller
thebackup serve &
worker=$!
for n in $(seq 100);do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then break;fi;sleep .1;done
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
denied(){ if ctl "$1" "$2" >/dev/null 2>&1;then echo 'Unexpected access';exit 1;fi; }
waitjob(){
 for n in $(seq 200);do
  status=$(ctl root '{"Action":"status","Account":"alice"}')
  current=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]]; then echo "got $current instead of $1";exit 1;fi
  sleep .2
 done
 exit 1
}
inventory='{"Action":"databaseInventory","Account":"alice","Engine":"postgres"}'
denied partner "$inventory"
denied alice "$inventory"
rows=$(ctl root "$inventory")
[[ $rows == *alice_shop* && $rows == *alice_reports* && $rows != *bob_store* ]]
denied root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Foreign","Scope":{"Parts":["postgres"],"Postgres":{"Mode":"only","Names":["bob_store"]}}}}'
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Shop","Scope":{"Parts":["postgres"],"Postgres":{"Mode":"except","Names":["alice_reports"],"MaxMiB":100}}}}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[0]{ID}')
test "${#plan}" = 64
ctl root "$(printf '{"Account":"alice","Action":"backup","PlanID":"%s"}' "$plan")" >/dev/null
waitjob Completed
point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $pt=decode_json($_)->{State}{Points}[0];die unless $pt->{Partial} && $pt->{SelectedDatabases}==1 && $pt->{SkippedDatabases}==1;print $pt->{ID}')
copy=$(thebackup recover alice "$point")
test "$(cd "$copy" && find . -type f)" = ./psql/alice_shop.tar
pg_restore --list "$copy/psql/alice_shop.tar" >/tmp/toc
grep -q 'TABLE DATA public stock' /tmp/toc
echo 'PASS: PostgreSQL inventory, filtered tar archive and exact absence of grant, user and sibling data'
list=$(printf '{"Action":"databases","Account":"alice","ID":"%s","Engine":"postgres"}' "$point")
restore=$(printf '{"Action":"restoreDatabase","Account":"alice","ID":"%s","Path":"psql/alice_shop.tar"}' "$point")
download=$(printf '{"Action":"downloadDatabase","Account":"alice","ID":"%s","Path":"psql/alice_shop.tar"}' "$point")
ctl root '{"Action":"policy","Account":"alice","DatabaseRecovery":true}' >/dev/null
denied alice "$list"
denied alice "$restore"
ctl root '{"Action":"policy","Account":"alice","PostgresRecovery":true}' >/dev/null
denied partner "$restore"
denied bob "$list"
entries=$(ctl alice "$list")
[[ $entries == *alice_shop.tar* && $entries != *psql_grants* && $entries != *bob_store* ]]
denied alice "$(printf '{"Action":"restoreDatabase","Account":"alice","ID":"%s","Path":"psql/1psql_users.sql"}' "$point")"
ctl alice "$download" >/dev/null
waitjob Completed
jobid=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}')
fetch=$(printf '{"Account":"alice","Action":"fetch","ID":"%s"}' "$jobid")
ctl alice "$fetch" | cmp - "$copy/psql/alice_shop.tar"
ctl root '{"Action":"policy","Account":"alice"}' >/dev/null
denied alice "$fetch"
ctl root '{"Action":"policy","Account":"alice","PostgresRecovery":true}' >/dev/null
pg alice_shop -c "UPDATE stock SET title='newer' WHERE id=1"
ctl alice "$restore" >/dev/null
waitjob Completed
newdb=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $j=decode_json($_)->{State}{Jobs}[0];die unless $j->{Tables}==1;print $j->{Result}')
[[ $newdb =~ ^alice_tb[a-f0-9]{12}$ ]]
test "$(pg "$newdb" -c 'SELECT title FROM stock')" = saved
test "$(pg "$newdb" -c "SELECT tableowner FROM pg_tables WHERE tablename='stock'")" = alice
test "$(pg alice_shop -c 'SELECT title FROM stock')" = newer
test "$(pg bob_store -c 'SELECT id FROM stock')" = 2
echo 'PASS: authenticated PostgreSQL download, revocation, unprivileged restore, owned copy and unchanged source and sibling'
# "All except selected" must include the newly restored database.
touch /tmp/omit-new
again=$(printf '{"Account":"alice","Action":"backup","PlanID":"%s"}' "$plan")
ctl root "$again" >/dev/null
waitjob Failed
printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $s=decode_json($_)->{State};die unless @{$s->{Points}}==1 && $s->{Jobs}[0]{Problem} =~ /dump is missing/'
rm /tmp/omit-new
touch /tmp/gzip
ctl root "$again" >/dev/null
waitjob Completed
compressed=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $p=decode_json($_)->{State}{Points}[0];die unless $p->{SelectedDatabases}==2 && $p->{SkippedDatabases}==1;print $p->{ID}')
[[ $compressed != "$point" && ${#compressed} = 64 ]]
pg alice_shop -c "UPDATE stock SET title='live'"
ctl alice "$(printf '{"Action":"restoreDatabase","Account":"alice","ID":"%s","Path":"psql/alice_shop.tar.gz"}' "$compressed")" >/dev/null
waitjob Completed
second=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{Result}')
[[ $second =~ ^alice_tb[a-f0-9]{12}$ && $second != "$newdb" ]]
test "$(pg "$second" -c 'SELECT title FROM stock')" = newer
test "$(pg "$newdb" -c 'SELECT title FROM stock')" = saved
test "$(pg alice_shop -c 'SELECT title FROM stock')" = live
echo 'PASS: gzip archive restore preserves the original and the first recovery'
pg postgres -c 'ALTER ROLE alice CREATEDB'
ctl alice "$restore" >/dev/null
waitjob Failed
pg postgres -c 'ALTER ROLE alice NOCREATEDB'
test "$(pg bob_store -c 'SELECT id FROM stock')" = 2
echo 'PASS: rejected elevated restore role'

# Optional larger round trip. Measure queue-to-completion time and
# compare every recovered row independently of the archive metadata.
if [[ ${TEST_PERFORMANCE:-0} != 1 ]];then exit 0;fi
rm /tmp/gzip
su-exec alice psql -X -v ON_ERROR_STOP=1 alice_shop <<'SQL'
CREATE TABLE sales(id bigint PRIMARY KEY,reference varchar(64),quantity integer, description text);
INSERT INTO sales SELECT i,'order-'||i,(i*7)%197,repeat('item '||i||' ',10) FROM generate_series(1,1000000)i;
SELECT count(*),pg_size_pretty(pg_database_size('alice_shop')) FROM sales;
SQL
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Large store","Scope":{"Parts":["postgres"],"Postgres":{"Mode":"only","Names":["alice_shop"],"MaxMiB":512}}}}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[-1]{ID}')
test "${#plan}" = 64
capture(){
 before=$(date +%s%3N)
 ctl root "$(printf '{"Account":"alice","Action":"backup","PlanID":"%s"}' "$plan")" >/dev/null
 waitjob Completed
 echo "capture $(( $(date +%s%3N)-before )) ms"
 point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $pt=decode_json($_)->{State}{Points}[0];die unless $pt->{Partial} && $pt->{SelectedDatabases}==1 && $pt->{SkippedDatabases}>=3;print $pt->{ID}')
 printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $pt=decode_json($_)->{State}{Points}[0];print "dump $pt->{Bytes} bytes, packed $pt->{Added} bytes\n";'
}
capture
pg alice_shop -c "UPDATE sales SET description='updated' WHERE id=34567"
capture
export_rows(){
 su-exec alice psql -X -v ON_ERROR_STOP=1 "$1" -c 'COPY (SELECT * FROM sales ORDER BY id) TO STDOUT WITH (FORMAT binary)'
}
export_rows alice_shop > /tmp/expected
pg alice_shop -c "UPDATE sales SET description='current' WHERE id=34567"
before=$(date +%s%3N)
ctl alice "$(printf '{"Action":"restoreDatabase","Account":"alice","ID":"%s","Path":"psql/alice_shop.tar"}' "$point")" >/dev/null
waitjob Completed
echo "restore $(( $(date +%s%3N)-before )) ms"
db=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $j=decode_json($_)->{State}{Jobs}[0];die unless $j->{Tables}==2;print $j->{Result}')
[[ $db = alice_tb* ]]
test "$(pg "$db" -c 'SELECT count(*) FROM sales')" = 1000000
export_rows "$db" | cmp /tmp/expected -
test "$(pg "$db" -c 'SELECT description FROM sales WHERE id=34567')" = updated
test "$(pg alice_shop -c 'SELECT description FROM sales WHERE id=34567')" = current
test "$(pg bob_store -c 'SELECT id FROM stock')" = 2
echo 'PASS: byte-for-byte match on all 1,000,000 sales records, original and sibling preserved'
