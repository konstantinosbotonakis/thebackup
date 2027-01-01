#!/bin/bash
# Real Linux users, queue, vault and restic. Only cPanel is simulated.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/thebackup /var/cpanel/{users,suspended}
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob carol partner;do adduser -D "$u";done
record(){ printf 'STARTDATE=%s\nOWNER=%s\nPLAN=%s\nDNS=%s.example.test\n' "${4:-100}" "$2" "$3" "$1" >"/var/cpanel/users/$1"; }
record alice partner shop
record bob partner blog
record carol root shop
record partner root reseller
cat >/usr/local/cpanel/bin/whmapi1 <<'SH'
#!/usr/bin/perl
use strict;
use JSON::PP;
my $p=decode_json(do { local $/; <STDIN> });
my ($user,$module,$fn)=@$p{qw(cpanel.user cpanel.module cpanel.function)};
my $data;
if ($module eq 'Quota' && $fn eq 'get_local_quota_info'){
 if (-e "/tmp/quota-reads") { open my $log, ">>", "/tmp/quota-reads" or die;print $log "$user\n";close $log or die; }
 $data={bytes_used=>($user eq 'alice' ? 10000 : 10001),inodes_used=>($user eq 'bob' ? 0 : 7)};
} elsif ($module eq 'Mysql' && $fn eq 'get_restrictions'){
 $data={prefix=>$user.'_'};
} elsif ($module eq 'Mysql' && $fn eq 'list_databases'){
 $data=[{database=>$user.'_store',disk_usage=>12345}];
} else {die}
print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>1,data=>$data}}});
SH
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
user=${@: -2:1}
dest="${!#}/cpmove-$user"
echo "$user" >>/tmp/captures
mkdir -p "$dest"/{homedir,mysql}
echo "$user" >"$dest/homedir/index.php"
echo "SELECT '$user';" >"$dest/mysql/${user}_store.sql"
echo "unrelated" >"$dest/mysql/other_store.sql"
if test -f /tmp/change;then sed -i 's/^OWNER=.*/OWNER=root/' "/var/cpanel/users/$user";fi
SCRIPT
chmod +x /usr/local/cpanel/{scripts/pkgacct,bin/whmapi1}
thebackup enrol alice /tmp/repo-alice --reseller
thebackup enrol bob /tmp/repo-bob
thebackup enrol carol /tmp/repo-carol
mkdir /srv/data
thebackup enrol-directory reports /srv/data /tmp/repo-reports
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
deny(){ if ctl "$1" "$2" >/dev/null 2>&1;then echo "unexpected access at line ${BASH_LINENO[0]}";exit 1;fi; }
start(){
 thebackup serve &
 pid=$!
 for i in $(seq 100);do if ctl root '{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
status(){ ctl root "$(printf '{"Action":"status","Account":"%s"}' "$1")"; }
waitjob(){
 for n in $(seq 240);do
  current=$(status "$1" | perl -MJSON::PP -0777 -ne 'my $j=decode_json($_)->{State}{Jobs};print $j->[0]{State} if @$j')
  if [[ $current == "$2" ]];then return;fi
  if [[ -n $current && $current != Queued && $current != Running ]];then echo "got $current instead of $2";exit 1;fi
  sleep .2
 done
 exit 1
}
limits(){ ctl root "$(printf '{"Action":"queueLimits","Limits":{"Paused":%s,"Workers":2,"BackupWorkers":2}}' "$1")" >/dev/null; }
groups(){ ctl root '{"Action":"groupJobs"}'; }
first(){ groups | perl -MJSON::PP -0777 -ne 'print encode_json(decode_json($_)->{Groups}[0])'; }
preview(){ ctl root "$(printf '{"Action":"previewGroup","Group":%s}' "$1")"; }
run_request(){
 local g approval
 g=$(first)
 approval=$(preview "$g" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{GroupPreview}{Approval}')
 printf '{"Action":"runGroup","Group":%s,"Approval":"%s"}' "$g" "$approval"
}
start
ctl root '{"Action":"accountTags","Account":"carol","Tags":["vip"]}' >/dev/null
# Browser fixture ready
if [[ "${1:-}" = filters ]];then source /tests/filter-lab.sh;exit;fi
deny alice '{"Action":"accountTags","Account":"alice","Tags":["vip"]}'
deny partner '{"Action":"groupJobs"}'
deny alice '{"Action":"previewGroup","Group":{"Filter":{"Status":"active","All":true}}}'
deny root '{"Action":"saveGroup","Group":{"Plan":{"Name":"Unsafe","Scope":{"Parts":["account"]}},"Filter":{"Status":"active"}}}'
filter='{"Status":"active","Rows":[[{"Field":"owner","Values":["partner"]},{"Field":"tag","Values":["vip"]}],[{"Field":"package","Values":["shop"]}]]}'
selection=$(preview "{\"Filter\":$filter}")
[[ $selection == *alice* && $selection == *carol* && $selection != *bob* && $selection != *reports* ]]
test "$(preview '{"Filter":{"Status":"active","Rows":[[{"Field":"disk","Values":["10000"]}]]}}' | perl -MJSON::PP -0777 -ne 'print join " ",map {$_->{Name}} @{decode_json($_)->{GroupPreview}{Members}}')" = alice
preview '{"Filter":{"Status":"active","Rows":[[{"Field":"inodes","Values":["10"],"Exclude":true}]]}}' | grep -q '"Unavailable":\["bob"\]'
echo 'PASS: OR within rows, AND between rows, quota boundaries, missing usage, tags, reseller denial and directory isolation'
limits true
# Midnight must not pass during the test, so use a place where it is about noon.
ZONE=$(printf 'Etc/GMT%+d' $((10#$(date -u +%H)-12)))
export ZONE
save=$(printf '{"Action":"saveGroup","Group":{"Plan":{"Name":"Retail fleet","Scope":{"Parts":["home","mysql"],"MySQL":{"Mode":"only","Names":["store"]}},"Times":[{"At":"00:00","Calendar":{"Zone":"%s"}}]},"Filter":%s}}' "$ZONE" "$filter")
deny alice "$save"
ctl root "$save" >/dev/null
waitjob alice Queued
waitjob carol Queued
status bob | grep -q '"Jobs":null'
old=$(first)
stop
start
record alice root shop
limits false
waitjob alice Cancelled
waitjob carol Completed
test "$(cat /tmp/captures)" = carol
stop
start
status carol | perl -MJSON::PP -0777 -ne 'die unless 1==grep {$_->{Action} eq "scheduled"} @{decode_json($_)->{State}{Jobs}}'
point=$(status carol | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
copy=$(thebackup recover carol "$point")
test "$(cat "$copy/homedir/index.php")" = carol
test "$(cd "$copy";find . -type f | sort)" = $'./homedir/index.php\n./mysql/carol_store.sql'
echo 'PASS: schedule, restart without replay, changed owner before worker start and account-specific database suffix'
stale=$(run_request)
record bob partner shop
deny root "$stale"
ctl root '{"Action":"accountTags","Account":"carol","Tags":[]}' >/dev/null
touch /tmp/change
ctl root "$(run_request)" | grep -q '"Queued":true'
waitjob bob Cancelled
status bob | grep -q '"Points":null'
rm /tmp/change
record bob partner shop
record alice partner shop 200
preview "$(first)" | grep -q '"Unavailable":\["alice"\]'
ctl root "$(run_request)" | grep -q '"Queued":true'
waitjob bob Completed
private=$(ctl bob '{"Action":"status","Account":"bob"}')
[[ $private != *'Retail fleet'* && $private != *GroupSlots* && $private != *GroupVersion* && $private != *Tags* && $private != *'"mysql"'* ]]
test "$(grep -c ^bob$ /tmp/captures)" = 2
echo 'PASS: live package changes, stale preview, mid-capture transfer, replaced account and private history'
touch /var/cpanel/suspended/bob
deny bob '{"Action":"list"}'
selection=$(preview '{"Filter":{"Status":"active","All":true}}')
[[ $selection != *bob* && $selection == *carol* ]]
selection=$(preview '{"Filter":{"Status":"suspended","All":true}}')
[[ $selection == *bob* && $selection != *carol* ]]
change=$(first | perl -MJSON::PP -0777 -ne 'my $g=decode_json($_);$g->{Filter}={Status=>"suspended",All=>JSON::PP::true};$g->{Plan}{Scope}={Parts=>["home"]};$g->{Plan}{Times}=[];print encode_json({Action=>"saveGroup",Group=>$g})')
ctl root "$change" >/dev/null
deny root "$change"
deny root "$(printf '{"Action":"removeGroup","Group":%s}' "$old")"
ctl root "$(run_request)" | grep -q '"Queued":true'
waitjob bob Completed
test "$(grep -c ^bob$ /tmp/captures)" = 3
deny bob '{"Action":"list"}'
ctl root "$(printf '{"Action":"removeGroup","Group":%s}' "$(first)")" >/dev/null
stop
start
[[ $(groups) != *'Retail fleet'* ]]
test "$(thebackup points bob | perl -MJSON::PP -0777 -ne 'print scalar @{decode_json($_)}')" = 2
echo 'PASS: explicit suspended-account job without restoring access, stale edit protection and retained backups after removal'

# Automatically enrol only new active matches in a distinct repository.
adduser -D delta
adduser -D echoacct
record delta partner growth
record echoacct partner growth
touch /var/cpanel/suspended/echoacct
mkdir -p /srv/profiles/delta
echo 'original' >/srv/profiles/delta/keep
printf '{"newstore":"/srv/profiles"}' >/etc/thebackup/destinations
chmod 600 /etc/thebackup/destinations
deny partner '{"Action":"groupProfiles"}'
deny root '{"Action":"saveGroup","Group":{"Plan":{"Name":"Bad destination","Scope":{"Parts":["home"]}},"Enrol":"/tmp/path","Filter":{"Status":"active","All":true}}}'
rules='{"Status":"any","Rows":[[{"Field":"package","Values":["growth"]}]]}'
[[ $(preview "{\"Filter\":$rules}") != *'delta'* ]]
ctl root "$(printf '{"Action":"saveGroup","Group":{"Plan":{"Name":"New stores","Scope":{"Parts":["home"]}},"Enrol":"newstore","Filter":%s}}' "$rules")" >/dev/null
selection=$(preview "$(first)")
[[ $selection == *delta* && $selection == *'"New":true'* && $selection != *echoacct* && $selection != */srv/profiles* ]]
test ! -e /etc/thebackup/delta.json
stale=$(run_request)
record delta partner growth 101
deny root "$stale"
stale=$(run_request)
printf '{"newstore":"/srv/changed"}' >/etc/thebackup/destinations
deny root "$stale"
test ! -e /srv/changed
test ! -e /etc/thebackup/delta.json
printf '{"newstore":"/srv/profiles"}' >/etc/thebackup/destinations
ctl root "$(run_request)" | grep -q '"Queued":true'
waitjob delta Completed
test ! -e /etc/thebackup/echoacct.json
test "$(cat /srv/profiles/delta/keep)" = original
test "$(find /srv/profiles -maxdepth 2 -name config | wc -l)" = 1
test -f /srv/profiles/delta-*/config
deny partner '{"Action":"status","Account":"delta"}'
ctl delta '{"Action":"list"}' |grep -q '"Role":"Account"'
ctl root '{"Action":"groupJobs"}' |grep -q '"Enrolled":\["delta"\]'
echo 'PASS: fresh keys and isolated automatic enrolment, destination change, reused name, suspended match and no inherited reseller grant'
adduser -D foxtrot
record foxtrot root growth
change=$(first | perl -MJSON::PP -0777 -ne 'my $g=decode_json($_);$g->{Plan}{Times}=[{At=>"00:00",Calendar=>{Zone=>$ENV{ZONE}}}];print encode_json({Action=>"saveGroup",Group=>$g})')
ctl root "$change" >/dev/null
for n in $(seq 240);do if test -f /etc/thebackup/foxtrot.json && status foxtrot >/dev/null 2>&1;then break;fi;sleep .2;done
waitjob foxtrot Completed
waitjob delta Completed
stop
start
status foxtrot | perl -MJSON::PP -0777 -ne 'my @j=map {$_->{Action}} @{decode_json($_)->{State}{Jobs}};die "@j" unless 1==grep {$_ eq "scheduled"} @j;die "@j" if grep {!/^(scheduled|compact|check)$/} @j'
test "$(find /srv/profiles -maxdepth 2 -name config|wc -l)" = 2
test "$(grep -c ^delta$ /tmp/captures)" = 2
test "$(grep -c ^foxtrot$ /tmp/captures)" = 1
echo 'PASS: scheduled new account discovery, existing storage reused and no duplicate after restart'

# An account that no longer exists in cPanel keeps its old backups. It must not
# spoil the runs of all others.
settled(){
 for n in $(seq 240);do
  run=$(ctl root '{"Action":"groupRuns"}' | perl -MJSON::PP -0777 -ne 'my $r=decode_json($_)->{GroupRuns}[0];my $c=$r->{Counts};print "$r->{Status} $c->{Queued}/$c->{Matched}, $c->{Unavailable} unavailable" if $r->{Phase} eq "Done"')
  if [[ -n $run ]];then return;fi
  sleep .2
 done
 exit 1
}
record alice partner shop
deluser foxtrot 2>/dev/null
rm /var/cpanel/users/foxtrot
selection=$(preview "$(first)")
[[ $selection == *delta* && $selection != *foxtrot* ]] || { echo "$selection";exit 1; }
ctl root "$(run_request)" | grep -q '"Queued":true'
settled
test "$run" = 'Completed 1/1, 0 unavailable' || { echo "$run";exit 1; }
limits true
ctl root "$(run_request)" | grep -q '"Queued":true'
deluser delta 2>/dev/null
rm /var/cpanel/users/delta
limits false
settled
test "$run" = 'Cancelled 1/1, 0 unavailable' || { echo "$run";exit 1; }
echo 'PASS: a deleted account leaves shared jobs, also while its backup waits'
