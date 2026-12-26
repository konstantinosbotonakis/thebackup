#!/bin/bash
# cPanel gives an account another name. Its backups, jobs and permissions go on,
# and older backups can still be restored.
set -Eeuo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
mkdir -p /usr/local/thebackup /usr/local/cpanel/{scripts,bin} /run/thebackup /var/cpanel/{users,suspended}
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup;cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
account(){
 adduser -D "$1"
 echo "site of $1" >"/home/$1/index.html"
 printf 'USER=%s\nDNS=%s.example.test\nSTARTDATE=%s\nOWNER=%s\nPLAN=shop\n' "$1" "$1" "$2" "$3" >"/var/cpanel/users/$1"
}
account partner 100 root;account alice 101 partner;account bob 102 partner
printf '15 3 * * * /bin/true nightly\n' | crontab -u alice -
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
name="${@: -2:1}" dest="${!#}/cpmove-${@: -2:1}"
echo "$name" >>/tmp/captures
mkdir -p "$dest"/{homedir,cp,cron,mysql}
for db in $(cat "/lab/databases-$name" 2>/dev/null);do echo "SELECT '$db';" >"$dest/mysql/$db.sql";done
cp -a "/home/$name/." "$dest/homedir/"
cp "/var/cpanel/users/$name" "$dest/cp/$name"
crontab -l -u "$name" >"$dest/cron/$name" 2>/dev/null || rm "$dest/cron/$name"
SCRIPT
cat >/usr/local/cpanel/bin/whmapi1 <<'PERL'
#!/usr/bin/perl
use strict;use JSON::PP;
die if join(" ",@ARGV) ne "--output=json --input=json uapi_cpanel";
my $r=decode_json(join "",<STDIN>);
my ($fn,$data)=($r->{"cpanel.function"},1);
if ($fn eq "list_databases" && $r->{"cpanel.module"} eq "Mysql"){
 open my $f,"<","/lab/databases-".$r->{"cpanel.user"} or die;
 $data=[map {chomp;{database=>$_}} <$f>];
}else{die unless $fn eq "has_feature" && $r->{name} eq "cron"}
print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>1,errors=>undef,data=>$data}}});
PERL
chmod 755 /usr/local/cpanel/scripts/pkgacct /usr/local/cpanel/bin/whmapi1
start(){
 thebackup serve 2>>/tmp/service.log &
 pid=$!
 for i in $(seq 100);do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid"||:; }
trap 'echo "failed at line $LINENO: $BASH_COMMAND"' ERR
trap 'code=$?;kill "$pid" 2>/dev/null||:;if test "$code" != 0;then tail -n 12 /tmp/service.log;fi' EXIT
as(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
ctl(){ as root "$1"; }
field(){ perl -MJSON::PP -0777 -ne "my \$d=decode_json(\$_);my \$v=$1;print \$v//''"; }
status(){ ctl "{\"Action\":\"status\",\"Account\":\"$1\"}"; }
finish(){
 for i in $(seq 240);do
  now=$(status "$1"|field '$d->{State}{Jobs}[0]{State}')
  if [[ $now = "${2:-Completed}" ]];then return;fi
  [[ $now = Queued || $now = Running ]]||{ echo "job $now";exit 1; }
  sleep .2
 done
 exit 1
}
backup(){ ctl "{\"Action\":\"backup\",\"Account\":\"$1\"}" >/dev/null;finish "$1"; }
names(){ as "$1" '{"Action":"list"}'|field 'join " ",sort map {$_->{Name}} @{$d->{Accounts}}'; }
points(){ status "$1"|field 'join " ",map {$_->{ID}} @{$d->{State}{Points}}'; }
# What cPanel does: the user number and the creation time stay, and the databases
# get the new name in front.
rename(){
 sed "s/^USER=.*/USER=$2/" "/var/cpanel/users/$1" >"/var/cpanel/users/$2";rm "/var/cpanel/users/$1"
 sed -i "s/^OWNER=$1\$/OWNER=$2/" /var/cpanel/users/*
 mv "/home/$1" "/home/$2"
 sed -i "s/^$1:/$2:/;s#/home/$1:#/home/$2:#" /etc/passwd /etc/group /etc/shadow
 if test -e "/lab/databases-$1";then sed "s/^$1_/$2_/" "/lab/databases-$1" >"/lab/databases-$2";rm "/lab/databases-$1";fi
 if test -e "/var/spool/cron/crontabs/$1";then mv "/var/spool/cron/crontabs/$1" "/var/spool/cron/crontabs/$2";fi
}
(umask 077;echo '{"cold":"/storage"}' >/etc/thebackup/destinations)
mkdir /storage /lab
printf 'alice_shop\nalice_blog\n' >/lab/databases-alice
thebackup enrol alice /storage/alice --reseller;thebackup enrol bob /storage/bob
start
ctl '{"Action":"policy","Account":"alice","Schedule":"23:58","Calendar":{"Zone":"UTC"},"OnDemand":true,"Retention":{"Last":5}}' >/dev/null
ctl '{"Action":"saveGroup","Group":{"Plan":{"Name":"Shops","Scope":{"Parts":["home"]}},"Filter":{"Status":"active","Rows":[[{"Field":"account","Values":["alice","bob"]}]]}}}' >/dev/null
ctl '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Shop data","Scope":{"Parts":["mysql"],"MySQL":{"Mode":"only","Names":["alice_shop"]}}}}' >/dev/null
backup alice
first=$(points alice)
test "${#first}" = 64
test "$(names partner)" = alice
key=$(cd /etc/thebackup;ls *.key | xargs)

rename partner dealer;rename alice alicia
stop;start
for i in $(seq 100);do if [[ $(names root) = 'alicia bob' ]];then break;fi;sleep .1;done
test "$(names root)" = 'alicia bob'
test "$(points alicia)" = "$first"
test "$(cd /etc/thebackup;ls *.key | xargs)" = "$key"
test "$(cd /etc/thebackup;ls *.json | xargs)" = 'alicia.json bob.json'
test "$(status alicia|field 'join "|",$d->{State}{Schedule},$d->{State}{OnDemand}?1:0,$d->{State}{Retention}{Last}')" = '23:58|1|5'
test "$(ctl '{"Action":"deletedAccounts"}'|field 'scalar @{$d->{Deleted}{Accounts}}')" = 0
for i in $(seq 100);do if [[ $(names dealer) = alicia ]];then break;fi;sleep .1;done
test "$(names dealer)" = alicia
test "$(names alicia)" = alicia
echo 'PASS: backups, schedule, permissions and the access of the reseller go on under the new names'

as alicia '{"Action":"backup","Account":"alicia"}' >/dev/null;finish alicia
second=$(points alicia | cut -d' ' -f1)
test "$(points alicia)" = "$second $first"
test "$(tail -1 /tmp/captures)" = alicia
old=$(thebackup recover alicia "$first");new=$(thebackup recover alicia "$second")
test "$(basename "$old") $(basename "$new")" = 'cpmove-alice cpmove-alicia'
test -e "$old/cp/alice" && test -e "$new/cp/alicia"
test "$(cat "$old/homedir/index.html")" = 'site of alice'
for id in "$first" "$second";do
 ctl "{\"Action\":\"cronReview\",\"Account\":\"alicia\",\"ID\":\"$id\"}" | grep -q nightly
done
rm /home/alicia/index.html
ctl "{\"Action\":\"previewFiles\",\"Account\":\"alicia\",\"ID\":\"$first\",\"Path\":\"homedir/index.html\"}" >/dev/null;finish alicia
ctl "{\"Action\":\"applyFiles\",\"Account\":\"alicia\",\"ID\":\"$(status alicia|field '$d->{State}{Jobs}[0]{ID}')\"}" >/dev/null;finish alicia
test "$(cat /home/alicia/index.html)" = 'site of alice'
echo 'PASS: a backup from before the rename opens, with its files and its cron table'

plan=$(status alicia|field '$d->{State}{Plans}[0]{ID}')
ctl "{\"Action\":\"backup\",\"Account\":\"alicia\",\"PlanID\":\"$plan\"}" >/dev/null;finish alicia
test "$(cd "$(thebackup recover alicia "$(points alicia|cut -d' ' -f1)")";find . -type f)" = ./mysql/alicia_shop.sql
echo 'PASS: a job for one database finds it under the name that cPanel gave it'

group=$(ctl '{"Action":"groupJobs"}'|field 'encode_json($d->{Groups}[0])')
[[ $group = *'"alicia"'* && $group != *'"alice"'* ]]
approval=$(ctl "{\"Action\":\"previewGroup\",\"Group\":$group}"|field '$d->{GroupPreview}{Approval}')
ctl "{\"Action\":\"runGroup\",\"Group\":$group,\"Approval\":\"$approval\"}" >/dev/null
finish alicia;finish bob
test "$(tail -2 /tmp/captures|sort|xargs)" = 'alicia bob'
echo 'PASS: a shared job that names the account follows'

# The service ended after it wrote the new settings and before it removed the old.
stop
perl -MJSON::PP -0777 -ne 'my $a=decode_json($_);$a->{Name}="alice";delete $a->{Former};print encode_json($a)' /etc/thebackup/alicia.json >/etc/thebackup/alice.json
chmod 600 /etc/thebackup/alice.json
start
test "$(names root)" = 'alicia bob';test ! -e /etc/thebackup/alice.json
# Somebody switches the new name on before the service has noticed the rename.
rename alicia alix
place=$(ctl '{"Action":"accountChoices"}'|field '$d->{GroupProfiles}{cold}')
on(){ printf '{"Action":"switchOn","Account":"%s","Destination":"cold","Approval":"%s","Schedule":"04:00","Calendar":{"Zone":"UTC"},"Retention":{"Last":3}}' "$1" "$place"; }
if ctl "$(on alix)" >/tmp/reply 2>&1;then exit 1;fi
grep -q 'had another name in cPanel' /tmp/reply
test "$(names root)" = 'alix bob'
test "$(points alix|wc -w)" = 4
test "$(points alix|xargs -n1|tail -1)" = "$first"
test "$(status alix|field '$d->{State}{Schedule}')" = 23:58
backup alix;test "$(points alix|wc -w)" = 5
echo 'PASS: an interrupted rename is finished, and a rename that nobody noticed yet starts no second history'

# Another customer gets the first name. The two never meet.
account alice 500 root
ctl "$(on alice)" >/dev/null;finish alice
test "$(names root)" = 'alice alix bob'
test "$(points alice|wc -w)" = 1
[[ $(points alix) != *"$(points alice)"* ]]
test "$(ls -d /storage/alice* | wc -l)" = 2
echo 'PASS: a new account with the former name gets a history and a storage place of its own'
