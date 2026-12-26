#!/bin/bash
# Real Linux account isolation and Exim routing evaluation. No messages
# are delivered, no mail listener is opened and there is no external network.
set -Eeuo pipefail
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
cp /tests/whm-mail-rules.pl /usr/local/cpanel/bin/whmapi1
cp /usr/local/cpanel/bin/whmapi1 /usr/local/cpanel/bin/uapi
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
test "${@: -2:1}" = alice
dest="${!#}/cpmove-alice"
mkdir -p "$dest"/{homedir,va,vf}
echo home >"$dest/homedir/site"
echo native-account-data >"$dest/va/example.test"
echo native-rule >"$dest/vf/example.test"
if test -f /lab/injected;then echo unsafe >"$dest/thebackup-globalFilters.json";fi
SCRIPT
chmod +x /usr/local/cpanel/{bin/{whmapi1,uapi},scripts/pkgacct}
cd /lab
touch route-test writes service-log
cat >exim.conf <<'CONF'
primary_hostname = mail.example.test
keep_environment =
disable_ipv6 = true
exim_user = exim
exim_group = exim
begin routers
known:
 driver = accept
 local_parts = inbox : sales
 transport = sink
catch:
 driver = redirect
 domains = example.test : shop.test : other.test : remote.test : bob.test
 allow_fail
 forbid_pipe
 forbid_file
 data = ${lookup{$domain}lsearch{/lab/defaults}}
accept_all:
 driver = accept
 transport = sink
begin transports
sink:
 driver = appendfile
 file = /dev/null
 user = exim
CONF
route(){ exim -C /lab/exim.conf -bt "$1" 2>&1; }
filter(){
 printf 'From: warehouse@provider.test\nTo: sales@example.test\nSubject: %s\n\nSynthetic message\n' "$2"|exim -C /lab/exim.conf -bf "/lab/$1.filter" 2>&1
}
cat >defaults <<'DATA'
example.test: inbox@example.test
other.test: :blackhole:
shop.test: ":fail: Unknown recipient"
remote.test: audit@external.test
keep.test: alice
protected.test: |private-program
bob.test: outside@other.invalid
DATA
cat >alice.json <<'DATA'
[
 {"filtername":"Invoices","enabled":1,"rules":[{"part":"$header_subject:","match":"contains","opt":"and","val":"Invoice"},{"part":"$header_from:","match":"contains","opt":null,"val":"warehouse"}],"actions":[{"action":"deliver","dest":"billing@external.test"},{"action":"finish"}]},
 {"filtername":"Offers","enabled":1,"rules":[{"part":"$header_subject:","match":"contains","val":"Offer"}],"actions":[{"action":"save","dest":"/dev/null"}]},
 {"filtername":"Hidden","enabled":0,"rules":[{"part":"$header_to:","match":"is","val":"Secret value"}],"actions":[{"action":"deliver","dest":"lost@remote.test"}]},
 {"filtername":"Special","enabled":1,"rules":[{"part":"$header_subject:","match":"contains","val":"Private data"}],"actions":[{"action":"pipe","dest":"private-program"}]}
]
DATA
cat >sales@example.test.json <<'DATA'
[
 {"filtername":"Quotes","enabled":"1","rules":[{"part":"$header_subject:","match":"contains","val":"Quote"}],"actions":[{"action":"deliver","dest":"desk@other.test"}]},
 {"filtername":"Dispatch","enabled":1,"rules":[{"part":"$header_subject:","match":"contains","val":"Dispatch"}],"actions":[{"action":"deliver","dest":"ops@external.test"}]}
]
DATA
echo 'private sibling' >outside@bob.test.json
thebackup enrol alice /tmp/repo-alice --reseller
ctl(){ printf '%s' "$2"|su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
start(){
 thebackup serve 2>>/lab/service-log &
 pid=$!
 for i in $(seq 100);do if ctl root '{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
trap 'echo "mail rule check failed at $LINENO";tail -5 /lab/service-log' ERR
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at ${BASH_LINENO[0]}";exit 1;fi; }
field(){ FIELD=$1 perl -MJSON::PP -0777 -ne 'my $o=decode_json($_);for(split /\./,$ENV{FIELD}){ $o=ref($o) eq "ARRAY"?$o->[$_]:$o->{$_} } print $o//""'; }
limits(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
status(){ ctl "$1" '{"Action":"status","Account":"alice"}'; }
value(){ status alice|field State.Jobs.0."$1"; }
job(){
 for i in $(seq 300);do
  result=$(status root)
  current=$(printf %s "$result"|field State.Jobs.0.State)
  if [[ $current = "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]];then echo "got $current instead of $1";tail -6 /lab/service-log;exit 1;fi
  sleep .2
 done
 exit 1
}
grant(){
 local approval
 approval=$(ctl root '{"Action":"resellerPermissions","Account":"alice"}'|field Reseller.Approval)
 ctl root "$(printf '{"Action":"saveReseller","Account":"alice","Target":"partner","Approval":"%s","Rules":%s}' "$approval" "$1")" >/dev/null
}
review(){ printf '{"Action":"%s","Account":"alice","ID":"%s","Routing":{"Kind":"%s"}}' "${3:-routingReview}" "${2:-$point}" "$1"; }
request(){
 local actor=$1 kind=$2 names=$3 id=${4:-$point} op=routingReview action=restoreMailRules
 if [[ $# = 4 ]];then op=routingUndoReview;action=undoMailRules;fi
 ctl "$actor" "$(review "$kind" "$id" "$op")"|TARGETS="$names" KIND="$kind" ID="$id" OP="$action" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Routing};my @choices;
 for my $name(split /,/,$ENV{TARGETS}){
  my @indexes=grep {my $r=$d->{Rows}[$_]{Saved};($r->{Name}//$r->{Scope}) eq $name} (0..$#{$d->{Rows}});
  die unless @indexes==1;push @choices,$indexes[0];
 }
 print encode_json({Action=>$ENV{OP},Account=>"alice",ID=>$ENV{ID},Routing=>{Kind=>$ENV{KIND},Confirm=>JSON::PP::true,External=>JSON::PP::true,Loss=>JSON::PP::true,Replace=>JSON::PP::true,Selected=>\@choices,Revision=>$d->{Revision}}});'
}
policy='{"Action":"policy","Account":"alice","MailRules":{"Defaults":true,"Global":true,"Mailbox":true}}'
start
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
job Completed
printf %s "$result" |perl -MJSON::PP -0777 -ne 'my $p=decode_json($_)->{State}{Points}[0];die unless $p->{Account} && $p->{MailRules}{Global} && $p->{MailRules}{Defaults} && $p->{MailRules}{Mailbox}'
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Routing","Scope":{"Parts":["defaultAddresses","globalFilters","mailboxFilters"]}}}'|field State.Plans.0.ID)
capture=$(printf '{"Action":"backup","Account":"alice","PlanID":"%s"}' "$plan")
ctl root "$capture" >/dev/null
job Completed
point=$(printf %s "$result"|field State.Points.0.ID)
test "$(printf %s "$result"|field State.Points.0.Files)" = 3
copy=$(thebackup recover alice "$point")
test "$(find "$copy" -type f|wc -l)" = 3
for kind in defaultAddresses globalFilters mailboxFilters;do test -s "$copy/thebackup-$kind.json";done
if grep -E 'Secret value|private-program|Private data|bob[.]test|outside@|native-|lost@' "$copy"/*.json;then exit 1;fi
mv "$copy" /lab/inspected
ctl root '{"Action":"policy","Account":"alice","MailRecovery":true,"MailboxRecovery":true,"ForwardRecovery":true,"DomainForwardRecovery":true}' >/dev/null
for actor in alice bob partner;do
 for kind in defaultAddresses globalFilters mailboxFilters;do deny ctl "$actor" "$(review "$kind")";done
done
if status alice |grep -q "$point";then exit 1;fi
for marker in foreign injected short-batch no-mail warn;do
 touch "$marker"
 ctl root "$capture" >/dev/null
 job Failed
 rm "$marker"
done
touch drop-during-read
ctl root "$capture" >/dev/null
job Failed
test -e removed
rm drop-during-read removed
echo 'PASS: full and scoped snapshots, no private commands, disabled rules or sibling data, strict partial capture failures'
cat >defaults <<'DATA'
example.test: :fail: Rejected
other.test: alice
shop.test: alice
remote.test: alice
keep.test: :blackhole:
protected.test: |private-program
bob.test: outside@other.invalid
DATA
cat >alice.json <<'DATA'
[{"filtername":"Existing","enabled":1,"rules":[{"part":"$header_subject:","match":"contains","val":"Existing"}],"actions":[{"action":"finish"}]}]
DATA
echo '[]' >sales@example.test.json
ctl root "$policy" >/dev/null
# Browser fixture ready
ctl root '{"Action":"policy","Account":"alice","MailRules":{"Defaults":true}}' >/dev/null
deny ctl alice "$(review globalFilters)"
deny ctl alice "$(review mailboxFilters)"
if status alice|grep -Eq '"globalFilters"|"mailboxFilters"';then exit 1;fi
ctl root "$policy" >/dev/null
for pair in defaultAddresses:defaultaddress mailboxFilters:blockers globalFilters:global_test;do
 touch "deny-${pair#*:}";deny ctl alice "$(review "${pair%:*}")";rm "deny-${pair#*:}"
done
touch moved
if ctl alice "$(review defaultAddresses)"|grep -q shop.test;then exit 1;fi
rm moved
touch forwarded
deny ctl alice "$(request alice defaultAddresses example.test)"
rm forwarded
touch removed
deny ctl alice "$(request alice mailboxFilters Quotes)"
rm removed
touch suspended
deny ctl alice "$(request alice defaultAddresses example.test)"
rm suspended
pick=$(request alice defaultAddresses example.test,other.test,shop.test,remote.test,keep.test)
deny ctl root "$pick"
deny ctl bob "$pick"
for flag in External Loss Replace Confirm;do deny ctl alice "$(printf %s "$pick"|sed "s/\"$flag\":true/\"$flag\":false/")";done
test ! -s writes
touch last-edit
ctl alice "$pick" >/dev/null
job Conflict
test ! -s writes
rm last-edit
deny ctl alice "$pick"
pick=$(request alice defaultAddresses example.test,other.test,shop.test,remote.test,keep.test)
limits true
ctl alice "$pick" >/dev/null
sed -i 's/^example.test:.*/example.test: alice/' defaults
limits false
job Conflict
test ! -s writes
sed -i 's/^example.test:.*/example.test: :fail: Rejected/' defaults
echo 'PASS: separate grants, live cPanel feature checks, moved domain, forwarding precedence, missing mailbox, stale queue and consent gates'
ctl alice "$pick" >/dev/null
job Completed
id=$(value ID)
test "$(value Routes)" = 5
test "$(value CanUndo)" = 1
route unknown@example.test |grep -q inbox@example.test
route unknown@other.test |grep -q 'is discarded'
route unknown@remote.test |grep -q audit@external.test
if route unknown@shop.test >/lab/bounce;then exit 1;fi
grep -q 'Unknown recipient' /lab/bounce
grep -qx 'keep.test: alice' defaults
route sales@example.test |grep -q 'router = known'
if grep -ER 'audit@external|Unknown recipient|"Selected"|private-program' /var/lib/thebackup/*/routingundo-*;then exit 1;fi
stop;start
undo=$(request alice defaultAddresses example.test,other.test,shop.test,remote.test,keep.test "$id")
deny ctl partner "$undo"
sed -i 's/^example.test:.*/example.test: alice/' defaults
deny ctl alice "$undo"
sed -i 's/^example.test:.*/example.test: inbox@example.test/' defaults
ctl alice "$undo" >/dev/null
job Completed
deny ctl alice "$undo"
deny ctl alice "$pick"
grep -qx 'example.test: :fail: Rejected' defaults
echo 'PASS: Exim local delivery, external redirect, discard, system inbox, bounce, existing mailbox protection and actor-bound undo after restart'
pick=$(request alice globalFilters Offers,Invoices)
ctl alice "$pick" >/dev/null
job Completed
global=$(value ID)
test "$(value Routes)" = 2
perl -MJSON::PP -0777 -ne 'die unless join(",",map {$_->{filtername}} @{decode_json($_)}) eq "Existing,Invoices,Offers"' alice.json
filter alice Invoice |grep -q 'Deliver message to: billing@external.test'
filter alice Other >/lab/nomatch
if grep -q 'billing@external.test' /lab/nomatch;then exit 1;fi
deny ctl alice "$pick"
deny ctl alice "$(request alice globalFilters Invoices)"
touch ambiguous
ctl alice "$(request alice globalFilters Invoices,Offers "$global")" >/dev/null
job Conflict
if grep -q delete_filter writes;then exit 1;fi
rm ambiguous
ctl alice "$(request alice globalFilters Invoices,Offers "$global")" >/dev/null
job Completed
perl -MJSON::PP -0777 -ne 'my $f=decode_json($_);die unless @$f==1&&$f->[0]{filtername} eq "Existing"' alice.json
echo 'PASS: real Exim global conditions, backup order, current filter preserved, disabled and pipe rules skipped, ambiguous scope refused'
grant '{"mailboxFilters":"allow"}'
deny ctl partner "$(review globalFilters)"
limits true
ctl partner "$(request partner mailboxFilters Quotes)" >/dev/null
job Queued
grant '{}'
job Cancelled
limits false
ctl alice "$(request alice mailboxFilters Dispatch,Quotes)" >/dev/null
job Completed
mailbox=$(value ID)
filter sales@example.test Quote |grep -q 'Deliver message to: desk@other.test'
filter sales@example.test Dispatch |grep -q 'Deliver message to: ops@external.test'
ctl alice "$(request alice mailboxFilters Quotes,Dispatch "$mailbox")" >/dev/null
job Completed
test "$(cat sales@example.test.json)" = '[]'
echo 'PASS: mailbox filters, real Exim positive and negative matches, reseller revocation and verified undo'
touch refuse-other.test
ctl alice "$(request alice defaultAddresses example.test,other.test)" >/dev/null
job Partial
test "$(value Routes)" = 1
test "$(value CanUndo)" = 1
[[ $(value Problem) = *'Then cPanel refused one.'* ]]
rm refuse-other.test
ctl alice "$(request alice defaultAddresses example.test "$(value ID)")" >/dev/null
job Completed
# Set a new condition for restores while the first of two changes is being written.
terms(){ ctl root '{"Action":"restoreConditions"}'|field "Conditions.$1"; }
touch hold-write
ctl alice "$(request alice defaultAddresses other.test,shop.test)" >/dev/null
for i in $(seq 400);do if test -f handed-off;then break;fi;sleep .1;done
ctl root "$(printf '{"Action":"saveCondition","Approval":"%s","Condition":{"Text":"Ask first."}}' "$(terms Revision)")" >/dev/null
rm hold-write handed-off
job Partial
ctl root "$(printf '{"Action":"removeCondition","Approval":"%s","Condition":{"ID":"%s"}}' "$(terms Revision)" "$(terms Items.0.ID)")" >/dev/null
test "$(value Routes)" = 1
test -z "$(value Unconfirmed)"
[[ $(value Problem) = *'Then the permission or the conditions'* ]]
grep -qx 'other.test: :blackhole:' defaults
grep -qx 'shop.test: alice' defaults
ctl alice "$(request alice defaultAddresses other.test "$(value ID)")" >/dev/null
job Completed
grep -qx 'other.test: alice' defaults
echo 'PASS: a condition set halfway stops the rest, says so, and keeps the finished change with its undo'
touch no-ack
ctl alice "$(request alice defaultAddresses example.test)" >/dev/null
job Completed
test "$(value CanUndo)" = 1
ctl alice "$(request alice mailboxFilters Quotes)" >/dev/null
job Partial
test "$(value Unconfirmed)" = 1
test -z "$(value CanUndo)"
rm no-ack
echo '[]' >sales@example.test.json
rm calls
ctl alice "$(review defaultAddresses)" >/dev/null
sort calls | uniq -c | awk '{print $2"="$1}' | paste -sd, | grep -qx 'get_application_information=1,has_feature=1,list_default_address=1,list_domains=1,list_pops=1,strict=1'
grep -qx 'bob.test: outside@other.invalid' defaults
grep -qx 'private sibling' outside@bob.test.json
if grep -ER 'billing@external|Quote|Invoice|private-program' /var/lib/thebackup/*/state.json service-log;then exit 1;fi
echo 'PASS: partial failure undo, lost acknowledgement, six cPanel calls for one review, protected history and unchanged neighbour'
touch many
before=$(date +%s%3N)
ctl root "$capture" >/dev/null
job Completed
echo "PASS: capture with 99 mailboxes in $(( $(date +%s%3N)-before )) ms"
test "$(wc -l <batches)" = 4
rm many
# A reported success with the wrong rule order is not a verified restore.
touch reorder
ctl alice "$(request alice globalFilters Invoices)" >/dev/null
job Partial
test "$(value Unconfirmed)" = 1
test -z "$(value CanUndo)"
rm reorder
# Interrupt the real worker after the isolated UAPI double changed the table.
touch hold-write
pick=$(request alice defaultAddresses other.test)
ctl alice "$pick" >/dev/null
for i in $(seq 400);do if test -f handed-off;then break;fi;sleep .1;done
test -e handed-off
id=$(value ID)
deny ctl alice "$(printf '{"Action":"cancel","Account":"alice","ID":"%s"}' "$id")"
kill -KILL "$pid"
wait "$pid" || test "$?" = 137
unset pid
rm hold-write
start
job Interrupted
test "$(value Unconfirmed)" = 1
test -z "$(value CanUndo)"
deny ctl root "$(printf '{"Action":"retryNow","Account":"alice","ID":"%s"}' "$id")"
deny ctl alice "$pick"
grep -qx 'other.test: :blackhole:' defaults
test "$(cat outside@bob.test.json)" = "private sibling"
echo 'PASS: unexpected filter order and interrupted default change flagged for review without replay'
