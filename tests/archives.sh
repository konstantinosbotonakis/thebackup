#!/bin/bash
# Real restic and Unix peers with local cPanel package and restore adapters.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users /srv/reports
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
test "$1" = --incremental
test "${@: -2:1}" = alice
dest="${!#}/cpmove-alice"
mkdir -p "$dest"/{homedir/public_html/cache,homedir/mail,mysql,cp}
echo 'index data' >"$dest/homedir/public_html/index.php"
echo 'cached page' >"$dest/homedir/public_html/cache/cached"
echo 'mail message' >"$dest/homedir/mail/message"
echo 'private config' >"$dest/cp/alice"
echo 'SELECT 42;' >"$dest/mysql/alice_shop.sql"
ln -s public_html "$dest/homedir/www"
ln -s /etc/apache2/logs/domlogs/alice "$dest/homedir/access-logs"
if test -f /lab/unsafe;then ln -s /etc/passwd "$dest/cp/escape";fi
SCRIPT
cat >/usr/local/cpanel/scripts/restorepkg <<'SCRIPT'
#!/bin/bash
set -eu
test -e /.dockerenv
test "$#" = 2
test "$1" = --restricted
test "$(basename "$2")" = cpmove-alice.tar.gz
test ! -e /var/cpanel/users/alice
mkdir -m 700 /lab/rebuilt
tar -xzf "$2" -C /lab/rebuilt
test "$(cat /lab/rebuilt/cpmove-alice/cp/alice)" = 'private config'
test "$(cat /lab/rebuilt/cpmove-alice/homedir/public_html/index.php)" = 'index data'
sed -i 's/^oldalice:/alice:/' /etc/passwd
mv /lab/alice.metadata /var/cpanel/users/alice
echo called >>/lab/restore-calls
SCRIPT
chmod +x /usr/local/cpanel/scripts/{pkgacct,restorepkg}
thebackup enrol alice /tmp/primary --reseller
thebackup add-copy alice mirror /tmp/mirror
echo totals >/srv/reports/daily
thebackup enrol-directory reports /srv/reports /tmp/reports
ctl(){ printf '%s' "$2"|su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at line ${BASH_LINENO[0]}";exit 1;fi; }
start(){
 thebackup serve 2>>/lab/service.log &
 pid=$!
 for i in $(seq 100);do if ctl root '{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
waitjob(){
 for n in $(seq 320);do
  status=$(ctl root "$(printf '{"Action":"status","Account":"%s"}' "$account")")
  current=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == ${1:-Completed} ]];then return;fi
  if [[ $current != Queued && $current != Running ]];then echo "got $current";tail -6 /lab/service.log;exit 1;fi
  sleep .25
 done
 exit 1
}
pointid(){ printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $pt=decode_json($_)->{State}{Points}[0];die unless length($pt->{Archive}{Snapshot})==64;print $pt->{ID}'; }
prepare(){ printf '{"Account":"alice","Action":"downloadArchive","ID":"%s","Path":"%s","Format":"%s"}' "$1" "$2" "$3"; }
resultid(){
 printf %s "$status" | NAME="$1" perl -MJSON::PP -0777 -ne 'my $j=decode_json($_)->{State}{Jobs}[0];die unless $j->{Result} eq $ENV{NAME};print $j->{ID}';
}
fetch(){ printf '{"Account":"alice","Action":"fetch","ID":"%s"}' "$1"; }
account=alice
start
ctl root '{"Action":"policy","Account":"alice","Format":"tar.gz"}' >/dev/null
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob
point=$(pointid)
sha=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'my $s=decode_json($_)->{State};die unless @{$s->{Points}}==1 && $s->{Points}[0]{Account} && $s->{Points}[0]{Files}==5;print $s->{Points}[0]{Archive}{SHA256}')
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Website","Scope":{"Format":"tar","Parts":["home"],"Include":["public_html"],"Exclude":["public_html/cache"]}}}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[0]{ID}')
capture=$(printf '{"Action":"backup","Account":"alice","PlanID":"%s"}' "$plan")
ctl root "$capture" >/dev/null
waitjob
partial=$(pointid)
# Browser fixture ready
stop
start
for u in alice partner;do
 private=$(ctl "$u" '{"Action":"status","Account":"alice"}')
 [[ $private != *"$sha"* && $private != *'"Archive":'* && $private != *'"Format":'* ]]
 deny ctl "$u" "$(prepare "$point" "" tar.gz)"
 deny ctl "$u" "$(prepare "$point" mysql tar)"
 deny ctl "$u" "$(prepare "$point" "homedir/../cp" tar)"
done
deny ctl root "$(prepare "$point" "" zip)"
deny ctl bob "$(prepare "$point" homedir tar)"
ctl root "$(prepare "$point" "" tar.gz)" >/dev/null
waitjob
request=$(fetch "$(resultid cpmove-alice.tar.gz)")
deny ctl alice "$request"
deny ctl partner "$request"
ctl root "$request" >/lab/admin.tar.gz
echo "$sha  /lab/admin.tar.gz" | sha256sum -c -
test "$(tar -xOzf /lab/admin.tar.gz cpmove-alice/mysql/alice_shop.sql)" = 'SELECT 42;'
test "$(tar -xOzf /lab/admin.tar.gz cpmove-alice/cp/alice)" = 'private config'
echo 'PASS: full archive checksum, owner and reseller denial, protected settings and database'
ctl alice "$(prepare "$point" homedir tar.gz)" >/dev/null
waitjob
request=$(fetch "$(resultid home-alice.tar.gz)")
deny ctl partner "$request"
deny ctl root "$request"
ctl alice "$request" >/lab/home.tar.gz
test "$(tar -xOzf /lab/home.tar.gz home-alice/public_html/index.php)" = 'index data'
if tar -tzf /lab/home.tar.gz|grep -E 'mysql|/cp/|^cpmove-';then exit 1;fi
ctl partner "$(prepare "$partial" homedir tar)" >/dev/null
waitjob
request=$(fetch "$(resultid home-alice.tar)")
ctl partner "$request" >/lab/reseller.tar
test "$(tar -tf /lab/reseller.tar|sort)" = $'home-alice/\nhome-alice/public_html/\nhome-alice/public_html/index.php'
sed -i s/partner/root/ /var/cpanel/users/alice
deny ctl partner "$request"
sed -i s/root/partner/ /var/cpanel/users/alice
deny ctl root "$(prepare "$partial" "" tar)"
echo 'PASS: home-only exports, exclusions, download quota, recipient privacy and reseller revocation'
full=$(thebackup archive alice "$point")
test "$(basename "$full")" = cpmove-alice.tar.gz
test "$(stat -c '%U:%a' "$full")" = root:600
cmp /lab/admin.tar.gz "$full"
scoped=$(thebackup archive alice "$partial")
test "$(basename "$scoped")" = partial-alice.tar
test "$(tar -tf "$scoped"|sort)" = $'partial-alice/\npartial-alice/homedir/\npartial-alice/homedir/public_html/\npartial-alice/homedir/public_html/index.php'
other=$(thebackup archive alice "$partial" --gzip)
test "$(tar -xOzf "$other" partial-alice/homedir/public_html/index.php)" = 'index data'
copy=$(thebackup recover alice "$partial")
test ! -e "$copy/homedir/public_html/cache"
test ! -e "$copy/mysql"
echo 'PASS: offline tar and gzip, granular recovery and partial package labelling'
account=reports
ctl root '{"Action":"policy","Account":"reports","Format":"tar"}' >/dev/null
ctl root '{"Action":"backup","Account":"reports"}' >/dev/null
waitjob
report=$(thebackup archive reports "$(pointid)")
test "$(tar -xOf "$report" directory-reports/daily)" = totals
echo 'PASS: administrator directory tar'
account=alice
touch /lab/unsafe
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Failed
printf %s "$status"|perl -MJSON::PP -0777 -ne 'my $s=decode_json($_)->{State};die unless @{$s->{Points}}==2 && $s->{Jobs}[0]{Problem}=~/Archive unavailable/'
ctl root '{"Action":"saveCondition","Condition":{"Text":"Check the account and destination."}}' >/dev/null
source /tests/hook-lab.sh
add "Restore guard" record restore before
add "Restore receipt" record restore after
stop
mv /tmp/primary /tmp/offline
mirror=$(thebackup points alice mirror | perl -MJSON::PP -0777 -ne 'my $a=decode_json($_);die unless @$a==2;print $a->[1]{ID}')
mirrorPartial=$(thebackup points alice mirror | perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{ID}')
mirrored=$(thebackup archive alice "$mirror" mirror)
cmp "$full" "$mirrored"
deny thebackup restore-missing alice "$mirror" mirror --confirm-new-account
mv /var/cpanel/users/alice /lab/alice.metadata
sed -i 's/^alice:/oldalice:/' /etc/passwd
review(){
 if thebackup restore-missing alice "$1" mirror --confirm-new-account >/lab/review 2>/lab/err;then exit 1;fi
 grep -q 'Check the account and destination.' /lab/review
 grep -q -- '--accept-conditions' /lab/err
 perl -MJSON::PP -0777 -ne 'my $a=decode_json($_)->{Approval};die unless length($a)==64;print $a' /lab/review
}
accepted=$(review "$mirror")
partialTerms=$(review "$mirrorPartial")
deny thebackup restore-missing alice "$mirror" mirror --confirm-new-account --accept-conditions "$partialTerms"
deny thebackup restore-missing alice "$mirrorPartial" mirror --confirm-new-account --accept-conditions "$partialTerms"
test ! -e /lab/restore-calls
test ! -e /var/tmp/receipts/events
thebackup restore-missing alice "$mirror" mirror --confirm-new-account --accept-conditions "$accepted"
test "$(cat /lab/restore-calls)" = called
test "$(wc -l </var/tmp/receipts/events)" = 2
perl -MJSON::PP -ne 'my $e=decode_json($_);die unless $e->{Event} eq "restore" && $e->{Action} eq "restoreMissing" && $e->{When} eq ($.==1?"before":"after") && $e->{Status} eq ($.==1?"Running":"Completed")' /var/tmp/receipts/events
echo 'PASS: offline restore hooks ran only after conditions, absence and package checks'
echo 'PASS: byte-identical offline mirror, refused partial and existing accounts, restricted archive handoff'
