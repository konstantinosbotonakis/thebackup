#!/bin/bash
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cp /tests/whm-dns.pl /usr/local/cpanel/bin/whmapi1
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
dest="$3/cpmove-alice"
mkdir -p "$dest"/{dnszones,homedir}
cat >"$dest/dnszones/example.test.db" <<'ZONE'
$ORIGIN example.test.
$TTL 3600
@ IN SOA ns1.example.test. admin.example.test. ( 2026122301 3600 900 86400 600 )
  IN NS ns1.example.test.
ns1 IN A 192.0.2.9
@ 900 IN MX 10 mail
mail IN A 192.0.2.7
www IN A 192.0.2.5
    IN A 192.0.2.6
; Name servers accept all of these. They must not block the other records.
mixed 300 IN TXT "first"
mixed 900 IN TXT "second"
mixed 900 IN TXT "second"
tab IN TXT "a	b"
long IN TXT "LONG" "LONG"
latin IN TXT "caf\233"
xn--mxac IN A 192.0.2.8
_dmarc 900 IN TXT "v=DMARC1; " "p=none"
ZONE
sed -i "s/LONG/$(printf 'k%.0s' $(seq 255))/g" "$dest/dnszones/example.test.db"
named-checkzone -q example.test "$dest/dnszones/example.test.db"
cp "$dest/dnszones/example.test.db" "$dest/dnszones/sibling.test.db"
ln -s example.test.db "$dest/dnszones/addon.test.db"
SCRIPT
chmod +x /usr/local/cpanel/{bin/whmapi1,scripts/pkgacct}
cat >/tmp/example.test.db <<'ZONE'
example.test. 3600 IN SOA ns1.example.test. admin.example.test. 2026122401 3600 900 86400 600
; line numbers must include this comment
$TTL 14400
example.test. 3600 IN NS ns1.example.test.
ns1.example.test. 3600 IN A 192.0.2.9
www.example.test. 300 IN A 192.0.2.11
www.example.test. 300 IN A 192.0.2.12
mail.example.test. 3600 IN A 192.0.2.7
new.example.test. 300 IN TXT "preserve new text"
latin.example.test. 300 IN TXT "other"
kept.example.test. 300 IN TXT "caf\233"
ZONE
zone=/tmp/example.test.db
named-checkzone -q example.test "$zone"
cp "$zone" /tmp/before
thebackup enrol alice /tmp/repo-alice --reseller
start(){
 thebackup serve &
 pid=$!
 for i in $(seq 100); do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
start
trap 'kill "$pid";wait "$pid"' EXIT
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
denied(){ if ctl "$1" "$2" >/dev/null 2>&1;then echo 'Unexpected access';exit 1;fi; }
waitjob(){
 for n in $(seq 180);do
  status=$(ctl root '{"Action":"status","Account":"alice"}')
  current=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]]; then echo "got $current instead of $1";exit 1;fi
  sleep .2
 done
 exit 1
}
limits(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
zones=$(printf '{"Account":"alice","Action":"zones","ID":"%s"}' "$point")
review=$(printf '{"Account":"alice","Action":"dnsReview","Target":"example.test","ID":"%s"}' "$point")
denied alice "$zones"
denied partner "$review"
ctl root '{"Action":"policy","Account":"alice","DNSRecovery":true}' >/dev/null
denied partner "$zones"
denied bob "$zones"
denied alice "$(printf '{"Account":"alice","Action":"dnsReview","Target":"sibling.test","ID":"%s"}' "$point")"
denied alice "$(printf '{"Account":"alice","Action":"dnsReview","Target":"addon.test","ID":"%s"}' "$point")"
# The hosting plan can leave the zone editor out. The administrator can still
# compare, and learns why cPanel refuses the restore.
touch /tmp/no-zoneedit
denied alice "$review"
ctl root "$review" | POINT="$point" perl -MJSON::PP -0777 -ne 'my $d=decode_json($_)->{DNS};
 print encode_json({Account=>"alice",Action=>"restoreDNS",ID=>$ENV{POINT},Target=>"example.test",Overwrite=>JSON::PP::true,DNS=>{Revision=>$d->{Revision},Groups=>[0]}})' >/tmp/without
ctl root "$(cat /tmp/without)" >/dev/null
waitjob Failed
[[ $status = *'"Problem":"The hosting plan of this account does not include this cPanel feature.'* ]]
cmp "$zone" /tmp/before
rm /tmp/no-zoneedit
ctl alice "$zones" | perl -MJSON::PP -0777 -ne 'die unless join(",",@{decode_json($_)->{Zones}}) eq "example.test"'
selection(){
 ctl alice "$review" | POINT="$point" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{DNS};
 die unless $d->{Protected}==3 && $d->{Identical}==2 && $d->{Skipped}==1;
 my @groups=grep {$d->{Changes}[$_]{Name} ne "new.example.test."} 0..$#{$d->{Changes}};
 die unless @groups==7;
 print encode_json({Account=>"alice",Action=>"restoreDNS",ID=>$ENV{POINT},Target=>"example.test",Overwrite=>JSON::PP::true,DNS=>{Revision=>$d->{Revision},Groups=>\@groups}});'
}
jobid(){ printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}'; }
restore=$(selection)
echo 'PASS: encrypted zone, domain ownership, symlink exclusion, cPanel opt-in and reseller isolation'
denied root "$restore"
denied alice "$(printf '%s' "$restore" | sed 's/true/false/')"
limits true
ctl alice "$restore" >/dev/null
sed -i 's/192.0.2.11/192.0.2.13/' "$zone"
limits false
waitjob Conflict
denied alice "$restore"
test ! -f /tmp/writes
echo 'PASS: changed zone with unchanged SOA serial blocked before write'
restore=$(selection)
limits true
ctl alice "$restore" >/dev/null
touch /tmp/reassigned
limits false
waitjob Failed
rm /tmp/reassigned
test ! -f /tmp/writes
cp "$zone" /tmp/before
touch /tmp/lost-ack
ctl alice "$restore" >/dev/null
waitjob Completed
rm /tmp/lost-ack
test "$(wc -l </tmp/writes)" = 1
grep -q 'preserve new text' "$zone"
grep -q 'MX 10 mail.example.test.' "$zone"
grep -q 'TXT "v=DMARC1; " "p=none"' "$zone"
grep -q '^mixed.example.test. 300 IN TXT "first"$' "$zone"
grep -c '^mixed.example.test. 900 IN TXT "second"$' "$zone" | grep -qx 1
grep -q '^tab.example.test. 3600 IN TXT "a	b"$' "$zone"
grep -Eq '^long.example.test. 3600 IN TXT "k{255}" "k{255}"$' "$zone"
grep -q '^xn--mxac.example.test. 3600 IN A 192.0.2.8$' "$zone"
grep -qx 'latin.example.test. 300 IN TXT "other"' "$zone"
grep -qx 'kept.example.test. 300 IN TXT "caf\\233"' "$zone"
grep -q '192.0.2.5$' "$zone"
grep -q '192.0.2.6$' "$zone"
if grep -q '192.0.2.1[23]$' "$zone";then exit 1;fi
ctl alice "$review" | perl -MJSON::PP -0777 -ne 'my $d=decode_json($_)->{DNS};die unless @{$d->{Changes}}==1 && $d->{Changes}[0]{Name} eq "new.example.test."'
echo 'PASS: one verified multi-record edit after lost acknowledgement, newer records kept'
undo=$(printf '{"Account":"alice","Action":"undoDNS","ID":"%s"}' "$(jobid)")
kill "$pid";wait "$pid";start
denied partner "$undo"
denied root "$undo"
history=$(find /var/lib/thebackup -name "dnsundo-$(jobid)" -type f)
test -f "$history"
test "$(stat -c %a "$history")" = 600
sed -i 's/192.0.2.13/192.0.2.200/' "$history"
grep -q '192.0.2.200' "$history"
ctl alice "$undo" >/dev/null
waitjob Failed
test "$(wc -l </tmp/writes)" = 1
sed -i 's/192.0.2.200/192.0.2.13/' "$history"
echo 'PASS: modified private undo data rejected before any API write'
ctl alice "$undo" >/dev/null
waitjob Completed
denied alice "$undo"
canonical(){ named-checkzone -q -D -o - example.test "$1" | sed -E 's/20261224[0-9]{2}/SERIAL/g' | sort; }
canonical /tmp/before > /tmp/old-records
canonical "$zone" > /tmp/new-records
test -s /tmp/new-records
cmp /tmp/old-records /tmp/new-records
echo 'PASS: verified undo after service restart and replay rejection'
ctl alice "$(selection)" >/dev/null
waitjob Completed
undo=$(printf '{"Account":"alice","Action":"undoDNS","ID":"%s"}' "$(jobid)")
sed -i 's/192.0.2.5$/192.0.2.8/' "$zone"
ctl alice "$undo" >/dev/null
waitjob Conflict
test "$(wc -l </tmp/writes)" = 3
grep -q '192.0.2.8$' "$zone"
echo 'PASS: guarded undo preserved subsequent edits'
cp /tmp/before "$zone"
touch /tmp/drift
ctl alice "$(selection)" >/dev/null
waitjob Partial
test "$(wc -l </tmp/writes)" = 4
[[ $status = *'"Unconfirmed":true'* ]]
echo 'PASS: read-back detects unrelated changes despite successful API response'
