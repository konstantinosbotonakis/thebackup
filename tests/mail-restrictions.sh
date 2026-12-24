#!/bin/bash
# Real Dovecot storage and Exim routing. Only the cPanel API is a fixture.
set -euo pipefail
source /tests/mail-lab.sh
trap 'echo "mail restriction assertion failed at line $LINENO"' ERR
guard=/var/lib/thebackup-incoming
mkdir -m 711 "$guard"
router(){
 {
  cat <<'CONF'
primary_hostname = mail.example.test
keep_environment =
disable_ipv6 = true
exim_user = exim
exim_group = exim
begin routers
CONF
  if [[ $1 = on ]];then cat /packaging/exim-incoming.conf;fi
  cat <<'CONF'
synthetic_incoming_suspension:
  driver = redirect
  local_part_suffix = +*
  local_part_suffix_optional
  local_parts = suspended
  domains = example.test
  allow_fail
  condition = ${if exists{/lab/suspended.suspend_incoming}{yes}{no}}
  data = :fail: Incoming suspended
sink:
  driver = accept
  transport = discard
begin transports
discard:
  driver = appendfile
  file = /dev/null
  user = exim
CONF
 } >/etc/exim/exim.conf
}
route_denied(){
 local decision
 if decision=$(exim -bt "$1");then echo "unexpected delivery";exit 1;fi
 [[ $decision = *"$2"* ]]
}
router on
# Let the synthetic Exim router stat the flag for the incoming suspension.
chmod 711 /lab
touch /lab/page /lab/shop.suspend_login /lab/shop.hold_outgoing /lab/receipts.suspend_outgoing /lab/receipts.suspend_login
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
point=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
review=$(printf '{"Action":"mailboxReview","Account":"alice","ID":"%s"}' "$point")
permissions(){ ctl root "$(printf '{"Account":"alice","Action":"policy","MailboxRecovery":true,"MailboxRestrictions":%s}' "$1")" >/dev/null; }
pause(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
choose(){
 ctl "$1" "$review" | POINT="$point" LOGIN="$2@example.test" perl -MJSON::PP -0777 -ne '
 my ($c)=grep {$_->{Saved}{Address} eq $ENV{LOGIN}} @{decode_json($_)->{Mailbox}{Accounts}};
 die if !$c || !$c->{Restrictions}{Revision};
 print encode_json({Account=>"alice",Action=>"restoreMailbox",ID=>$ENV{POINT},Target=>$ENV{LOGIN},
 Mailbox=>{Confirm=>JSON::PP::true,Restrictions=>JSON::PP::true,Revision=>$c->{Restrictions}{Revision}}});'
}
reseller(){
 local approval
 approval=$(ctl root '{"Action":"resellerPermissions","Account":"alice"}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Reseller}{Approval}')
 ctl root "$(printf '{"Action":"saveReseller","Account":"alice","Target":"partner","Approval":"%s","Rules":{"mailboxes":"allow","mailRestrictions":"%s"}}' "$approval" "$1")" >/dev/null
}
fresh(){
 kill "$pid"
 wait "$pid"
 start_queue
}
rm /lab/page /lab/shop.suspend_login /lab/shop.hold_outgoing /lab/receipts.suspend_outgoing /lab/receipts.suspend_login
touch /lab/missing /lab/receipts.hold_outgoing
sed -i '/^shop@/s/size=32M/size=8M/' /etc/dovecot/users
doveadm reload
sleep .4
permissions true
# Browser fixture ready
page_review(){
 ctl alice "$(printf '{"Account":"alice","Action":"mailboxReview","ID":"%s","Paged":true,"Search":"%s","Cursor":%s}' "$point" "$1" "$2")"
}
page_review "" 50|perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Mailbox};die unless $d->{Total}==123 && @{$d->{Accounts}}==50 && $d->{Accounts}[0]{Saved}{Address} eq "team048\@example.test" && $d->{Accounts}[-1]{Saved}{Address} eq "team097\@example.test";'
page_review TEAM12 0|perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Mailbox};die unless $d->{Total}==1 && @{$d->{Accounts}}==1 && $d->{Accounts}[0]{Saved}{Address} eq "team120\@example.test";'
echo 'PASS: limited review pages, exact offsets and case-insensitive search beyond the first page'
denied bob "$review"
denied partner "$review"
denied root '{"Action":"policy","Account":"alice","MailboxRestrictions":true}'
protected=$(choose alice suspended)
denied root "$protected"
denied alice "$(printf '%s' "$protected"|sed 's/"Restrictions":true/"Restrictions":false/')"
denied alice "$(printf '%s' "$protected"|sed 's/suspended@/receipts@/')"
permissions false
denied alice "$protected"
ctl alice "$review" |perl -MJSON::PP -0777 -ne 'die if /"Restrictions":\{/;'
permissions true
reseller deny
ctl partner "$review"|perl -MJSON::PP -0777 -ne 'die if /"Restrictions":\{/;'
reseller allow
partner_request=$(choose partner shop)
pause true
ctl partner "$partner_request" >/dev/null
reseller deny
pause false
waitjob Cancelled
denied partner "$partner_request"
touch /lab/disabled
denied alice "$protected"
rm /lab/disabled
test ! -e /lab/operations
echo 'PASS: separate quota and restriction approvals, actor and target binding, account permission and queued reseller revocation'
shop_request=$(choose alice shop)
pause true
ctl alice "$shop_request" >/dev/null
touch /lab/shop.suspend_outgoing
pause false
waitjob Conflict
rm /lab/shop.suspend_outgoing
test ! -e /lab/operations
touch /lab/ignore-suspend_login
ctl alice "$shop_request" >/dev/null
waitjob Partial
test "$(value Unconfirmed)" = 1
test ! -e /lab/shop.hold_outgoing
rm /lab/ignore-suspend_login
ctl alice "$(choose alice shop)" >/dev/null
waitjob Completed
test "$(value RestrictionsApplied)" = 1 && test "$(value CanUndo)" != 1
test -e /lab/shop.hold_outgoing && test -e /lab/shop.suspend_login
doveadm -f json quota get -u "$shop"|perl -MJSON::PP -0777 -ne 'my ($q)=grep {$_->{type} eq "STORAGE"} @{decode_json($_)};die unless $q->{limit}==8192;'
test "$(doveadm search -u "$shop" all |wc -l)" = 4
denied alice "$shop_request"
reseller allow
ctl partner "$(choose partner receipts)" >/dev/null
waitjob Completed
ctl partner '{"Action":"status","Account":"alice"}'|perl -MJSON::PP -0777 -ne '
 my $j=decode_json($_)->{State}{Jobs}[0];die unless $j->{RestrictionsApplied} && $j->{Target} eq "receipts\@example.test";'
reseller deny
ctl partner '{"Action":"status","Account":"alice"}'|perl -MJSON::PP -0777 -ne '
 my $j=decode_json($_)->{State}{Jobs}[0];die if $j->{RestrictionsApplied} || $j->{Target} || $j->{Point};'
test -e /lab/receipts.hold_outgoing
test -e /lab/receipts.suspend_login
test ! -e /lab/receipts.suspend_outgoing
test "$(doveadm search -u "$target" all|wc -l)" = 1
echo 'PASS: detected a false success, blocked stale work, restored sign-in and hold settings without changing quotas, existing holds or mail'
file="$guard/$(printf suspended@example.test|sha256sum|cut -d" " -f1|tr a-f A-F)"
ln -s /etc/passwd "$file"
denied alice "$protected"
unlink "$file"
printf foreign >"$file"
chmod 600 "$file"
denied alice "$protected"
test "$(cat "$file")" = foreign
rm "$file"
router off
ctl alice "$protected" >/dev/null
waitjob Failed
test ! -d /home/alice/mail/example.test/suspended
test -z "$(ls -A "$guard")"
router on
touch /lab/reject-suspend_incoming
ctl alice "$protected" >/dev/null
waitjob Partial
test "$(value Unconfirmed)" = 1
test "$(value MailboxCreated)" != 1
test "$(ls -A "$guard"|wc -l)" = 1
route_denied suspended@example.test 'TheBackup delivery check'
route_denied SUSPENDED+tag@example.test 'TheBackup delivery check'
exim -bt shop@example.test |grep -q 'router = sink'
exim -bt suspended@sibling.test|grep -q 'router = sink'
test ! -e /lab/suspended.suspend_login
fresh
denied alice "$protected"
route_denied suspended@example.test 'TheBackup delivery check'
ctl alice "$review"|perl -MJSON::PP -0777 -ne 'my ($s)=grep {$_->{Saved}{Address} eq "suspended\@example.test"} @{decode_json($_)->{Mailbox}{Accounts}};die unless $s->{Restrictions}{Pending};'
rm /lab/reject-suspend_incoming
touch /lab/lost-suspend_login
ctl alice "$(choose alice suspended)" >/dev/null
waitjob Partial
test -e /lab/suspended.suspend_login
test ! -e /lab/suspended.suspend_outgoing
route_denied suspended@example.test 'TheBackup delivery check'
rm /lab/lost-suspend_login
ctl alice "$(choose alice suspended)" >/dev/null
waitjob Completed
test "$(value RestrictionsApplied)" = 1
test "$(value CanUndo)" != 1
test "$(grep -c 'suspended add_pop' /lab/operations)" = 1
test "$(grep -c 'suspended suspend_login' /lab/operations)" = 1
test -z "$(ls -A "$guard")"
route_denied suspended@example.test 'Incoming suspended'
test -e /lab/suspended.suspend_outgoing
test "$(doveadm user -f uid suspended@example.test)" = "$(id -u alice)"
test "$(doveadm search -u other@example.test all|wc -l)" = 1
if grep -R -qE 'Tb8!|password_hash|send_welcome_email' /var/lib/thebackup/*/state.json;then exit 1;fi
echo 'PASS: fail-closed Exim routing, guarded incoming suspension across restart, lost acknowledgements and verified retry without recreating the address'
