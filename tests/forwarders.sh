#!/bin/bash
# Test routing decisions only. Exim never receives a message or opens a listener.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/thebackup /var/cpanel/users /lab
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cp /tests/whm-forwarders.pl /usr/local/cpanel/bin/whmapi1
cp /usr/local/cpanel/bin/whmapi1 /usr/local/cpanel/bin/uapi
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
test "${@: -2:1}" = alice
dest="${!#}/cpmove-alice"
mkdir -p "$dest"/{homedir,va,vad}
echo home >"$dest/homedir/site"
awk '/@example[.]test:/' /lab/addresses >"$dest/va/example.test"
awk '/^shop[.]test:/' /lab/domains >"$dest/vad/shop.test"
if test -f /lab/injected;then echo unsafe >"$dest/thebackup-forwarders.json";fi
SCRIPT
chmod +x /usr/local/cpanel/{bin/{whmapi1,uapi},scripts/pkgacct}
cd /lab
cat >exim.conf <<'CONF'
primary_hostname = mail.example.test
keep_environment =
disable_ipv6 = true
exim_user = exim
exim_group = exim
domainlist local_domains = example.test : shop.test : other.test : bob.test

begin routers
aliases:
  driver = redirect
  domains = +local_domains
  forbid_pipe
  forbid_file
  data = ${lookup{$local_part@$domain}lsearch{/lab/addresses}}
domains:
  driver = redirect
  domains = +local_domains
  forbid_pipe
  forbid_file
  data = ${lookup{$domain}lsearch{/lab/domains}{$local_part@$value}{}}
final:
  driver = accept
  transport = sink

begin transports
sink:
  driver = appendfile
  file = /dev/null
  user = exim
CONF
routes(){
 exim -C /lab/exim.conf -bt "$1" | awk '/^[^ ]/{print $1}' | sort
}
cat >addresses <<'DATA'
sales@example.test: leads@example.test, team@external.test
help@example.test: support@other.test
info@example.test: desk@example.test, desk@example.test
protected@example.test: team@external.test
removed@shop.test: manager@other.test
old@example.test: billing@shop.test
drop@example.test: :blackhole:
pipe@example.test: |restricted-program
system@example.test: sysuser
*@example.test: :fail:
sibling@bob.test: other@bob.test
DATA
cat >domains <<'DATA'
shop.test: other.test
protected.test: example.test
bob.test: sibling.test
DATA
test "$(routes sales@example.test)" = $'leads@example.test\nteam@external.test'
test "$(routes name@shop.test)" = name@other.test
sibling=$(routes sibling@bob.test)
test "$sibling" = other@sibling.test
thebackup enrol alice /tmp/repo-alice --reseller
start(){
 thebackup serve 2>>/lab/service-log &
 pid=$!
 for i in $(seq 100);do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
denied(){ if ctl "$1" "$2" >/dev/null 2>&1;then echo "unexpected access at line ${BASH_LINENO[0]}";exit 1;fi; }
waitjob(){
 for n in $(seq 240);do
  status=$(ctl root '{"Action":"status","Account":"alice"}')
  current=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]];then echo "got $current instead of $1";tail -4 /lab/service-log;exit 1;fi
  sleep .2
 done
 exit 1
}
limits(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
jobid(){ printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}'; }
restore(){
 ctl "$1" "$review" | POINT="$point" RULES="$2" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Forward};
 my @entries=split /,/,$ENV{RULES};
 my @selected;
 for my $key(@entries){
 my @indices=grep {$d->{Rows}[$_]{From}."=".$d->{Rows}[$_]{To} eq $key} (0..$#{$d->{Rows}});
 die unless @indices==1;
 push @selected,$indices[0];
 }
 print encode_json({Action=>"restoreForwarders",Account=>"alice",ID=>$ENV{POINT},Forward=>{Confirm=>JSON::PP::true,External=>JSON::PP::true,Domain=>JSON::PP::true,Revision=>$d->{Revision},Selected=>\@selected}});'
}
undo(){
 ctl "$1" "$(printf '{"Action":"forwardUndoReview","Account":"alice","ID":"%s"}' "$2")" | PARENT="$2" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Forward};die unless @{$d->{Rows}};
 print encode_json({Action=>"undoForwarders",Account=>"alice",ID=>$ENV{PARENT},Forward=>{Confirm=>JSON::PP::true,Revision=>$d->{Revision},Selected=>[0..$#{$d->{Rows}}]}});'
}
start
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
full=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'my $a=decode_json($_)->{State}{Points}[0];die unless $a->{ForwardIndex}&&$a->{Account};print $a->{ID}')
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Routing","Scope":{"Parts":["forwarders"]}}}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[0]{ID}')
capture=$(printf '{"Action":"backup","Account":"alice","PlanID":"%s"}' "$plan")
ctl root "$capture" >/dev/null
waitjob Completed
point=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'my $a=decode_json($_)->{State}{Points}[0];die unless $a->{ForwardIndex}&&$a->{Partial}&&$a->{Files}==1;print $a->{ID}')
review=$(printf '{"Action":"forwardReview","Account":"alice","ID":"%s"}' "$point")
copy=$(thebackup recover alice "$point")
test "$(cd "$copy";find . -type f)" = ./thebackup-forwarders.json
if grep -Eq 'bob.test|restricted-program|blackhole|sysuser' "$copy/thebackup-forwarders.json";then exit 1;fi
# Separate the deliberately decrypted offline recovery from private queue state.
test "$(stat -c '%U:%a' "$(dirname "$copy")")" = root:700
mv "$copy/thebackup-forwarders.json" /lab/inspected-forwarders.json
ctl root '{"Action":"policy","Account":"alice","MailRecovery":true}' >/dev/null
denied alice "$review"
denied partner "$review"
denied bob "$review"
[[ $(ctl partner '{"Action":"status","Account":"alice"}') != *"$point"* ]]
echo 'PASS: full and scoped captures, native package separation, no special actions, reseller and account isolation'
cat >addresses <<'DATA'
sales@example.test: leads@example.test
info@example.test: desk@example.test
protected@example.test: :fail:
sibling@bob.test: other@bob.test
DATA
cat >domains <<'DATA'
protected.test: newer.test
bob.test: sibling.test
DATA
test "$(routes sales@example.test)" = leads@example.test
test "$(routes name@shop.test)" = name@shop.test
both='{"Action":"policy","Account":"alice","ForwardRecovery":true,"DomainForwardRecovery":true}'
ctl root "$both" >/dev/null
# Browser fixture ready
ctl root '{"Action":"policy","Account":"alice","ForwardRecovery":true}' >/dev/null
address=$(ctl alice "$review")
[[ $address == *'team@external.test'* && $address != *'"Domain":true'* && $address != *'restricted-program'* ]]
ctl root '{"Action":"policy","Account":"alice","DomainForwardRecovery":true}' >/dev/null
domains=$(ctl alice "$review")
[[ $domains != *'sales@example.test'* && $domains == *'"Domain":true'* ]]
ctl root "$both" >/dev/null
touch /lab/no-domain
[[ $(ctl alice "$review") != *'"Domain":true'* ]]
rm /lab/no-domain
touch /lab/no-feature
[[ $(ctl alice "$review") != *'sales@example.test'* ]]
touch /lab/no-domain
denied alice "$review"
rm /lab/no-feature /lab/no-domain
touch /lab/moved
lost=$(ctl alice "$review")
[[ $lost != *'removed@shop.test'* && $lost == *'Destination domain left'* ]]
rm /lab/moved
sales='sales@example.test=team@external.test'
domain='shop.test=other.test'
help='help@example.test=support@other.test'
denied alice "$(restore alice 'info@example.test=desk@example.test')"
denied alice "$(restore alice 'protected@example.test=team@external.test')"
denied alice "$(restore alice 'protected.test=example.test')"
request=$(restore alice "$domain,$sales")
denied partner "$request"
denied root "$request"
denied alice "${request/\"External\":true/\"External\":false}"
denied alice "${request/\"Domain\":true/\"Domain\":false}"
denied alice "${request/\"Confirm\":true/\"Confirm\":false}"
test ! -e /lab/ops
echo 'PASS: feature gates, per-operator approval, changed domain, conflict and explicit destination consent'
limits true
ctl alice "$request" >/dev/null
waitjob Queued
touch /lab/no-feature /lab/no-domain
limits false
waitjob Failed
rm /lab/no-feature /lab/no-domain
test ! -e /lab/ops
limits true
ctl alice "$request" >/dev/null
echo 'added@example.test: sales@example.test' >>addresses
limits false
waitjob Conflict
test ! -e /lab/ops
sed -i '/^added@/d' addresses
echo 'PASS: queued restore blocked after grant revocation and concurrent routing edit'
ctl alice "$request" >/dev/null
waitjob Completed
parent=$(jobid)
test "$(cat ops)" = $'add_forwarder\nadd_domain_forwarder'
test "$(routes sales@example.test)" = $'leads@example.test\nteam@external.test'
test "$(routes name@shop.test)" = name@other.test
test "$(routes sibling@bob.test)" = "$sibling"
grep -qx 'protected.test: newer.test' domains
grep -qx 'protected@example.test: :fail:' addresses
denied alice "$request"
if grep -rE 'sales@example.test|team@external.test|shop.test|support@other.test' /var/lib/thebackup /lab/service-log;then exit 1;fi
stop
start
undoReq=$(undo alice "$parent")
denied root "$undoReq"
denied partner "$undoReq"
echo 'new@shop.test: added@example.test' >>addresses
denied alice "$undoReq"
sed -i '/^new@/d' addresses
ctl alice "$undoReq" >/dev/null
waitjob Completed
denied alice "$undoReq"
test "$(routes sales@example.test)" = leads@example.test
test "$(routes name@shop.test)" = name@shop.test
test "$(routes sibling@bob.test)" = "$sibling"
test "$(tail -2 ops)" = $'delete_domain_forwarder\ndelete_forwarder'
echo 'PASS: Exim address and domain routing, existing recipient preserved, encrypted undo after restart and replay refusal'
touch /lab/reject-sales
ctl alice "$(restore alice "$help,$sales")" >/dev/null
waitjob Partial
[[ $status = *'Then cPanel refused one.'* ]]
partial=$(jobid)
test "$(routes help@example.test)" = support@other.test
test "$(routes sales@example.test)" = leads@example.test
rm /lab/reject-sales
ctl alice "$(undo alice "$partial")" >/dev/null
waitjob Completed
test "$(routes help@example.test)" = help@example.test
touch /lab/ack-lost
writes=$(wc -l <ops)
ctl alice "$(restore alice "$help,$sales")" >/dev/null
waitjob Completed
rm /lab/ack-lost
test "$(wc -l <ops)" = $((writes+2))
test "$(routes sales@example.test)" = $'leads@example.test\nteam@external.test'
ctl alice "$(undo alice "$(jobid)")" >/dev/null
waitjob Completed
test "$(routes sales@example.test)" = leads@example.test
test "$(routes help@example.test)" = help@example.test
touch /lab/drift
ctl alice "$(restore alice "$sales")" >/dev/null
waitjob Partial
rm /lab/drift
printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $j=decode_json($_)->{State}{Jobs}[0]; die unless $j->{Unconfirmed} && !$j->{CanUndo} && $j->{Attempt}==1'
echo 'PASS: verified partial change undo, lost answers confirmed by reading back, and an unexpected change reported'
rm calls
ctl alice "$review" >/dev/null
sort calls | uniq -c | awk '{print $2"="$1}' | paste -sd, | grep -qx 'has_feature=2,list_domains=1,strict=1'
echo 'PASS: four cPanel calls for one review'
touch /lab/many
ctl root "$review" >/dev/null
test "$(cat /lab/batches)" = $'32\n32\n5'
rm /lab/many
echo 'PASS: 69 forwarding lookups in three bounded read-only batches'
for bad in no-mail wrong-scope short-batch injected;do
 touch "/lab/$bad"
 ctl root "$capture" >/dev/null
 waitjob Failed
 if [[ $bad != injected ]]; then
  printf %s "$status" | perl -MJSON::PP -0777 -ne 'die unless decode_json($_)->{State}{Jobs}[0]{Problem} =~ /mail features/'
 fi
 rm "/lab/$bad"
 printf %s "$status" | perl -MJSON::PP -0777 -ne 'die unless @{decode_json($_)->{State}{Points}}==2'
done
if grep -q 'pkgacct failed' /lab/service-log;then echo 'packager failed before inventory check';exit 1;fi
touch /lab/no-mail
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
printf %s "$status" |perl -MJSON::PP -0777 -ne 'my $p=decode_json($_)->{State}{Points}[0];die unless $p->{Account} && !$p->{ForwardIndex}'
echo 'PASS: no false readiness on missing service, foreign inventory or injected index, full package remains available'
