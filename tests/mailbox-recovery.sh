#!/bin/bash
# Sourced after the message tests in mail.sh with real local Dovecot storage.
set -euo pipefail
test -e /.dockerenv && test -d /lab
trap 'echo "mailbox recovery assertion failed at line $LINENO"' ERR
review=$(request mailboxReview "$point")
permissions(){ ctl root "$(printf '{"Account":"alice","Action":"policy","MailRecovery":%s,"MailboxRecovery":%s}' "$1" "$2")" >/dev/null; }
selectbox(){
 ctl "$1" "$review" | POINT="$point" LOGIN="$2@example.test" perl -MJSON::PP -0777 -ne '
 my ($item)=grep {$_->{Saved}{Address} eq $ENV{LOGIN}} @{decode_json($_)->{Mailbox}{Accounts}};
 die if !$item || $item->{Issue} || !$item->{Revision};
 print encode_json({Account=>"alice",Action=>"restoreMailbox",ID=>$ENV{POINT},Target=>$ENV{LOGIN},Mailbox=>{Revision=>$item->{Revision},Confirm=>JSON::PP::true}});'
}
checkquota(){
 doveadm -f json quota get -u "$1" | EXPECTED="$2" perl -MJSON::PP -0777 -ne '
 my ($q)=grep {$_->{type} eq "STORAGE"} @{decode_json($_)};die unless $q->{limit}==$ENV{EXPECTED}*1024'
}
limits(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
checkquota "$shop" 32
checkquota "$target" 16
mv /home/alice/mail/example.test/receipts /lab/before
sed -i '/^receipts@/d; /^shop@/s/size=32M/size=8M/' /etc/dovecot/users
touch /lab/hold /lab/missing
doveadm reload
sleep .4
checkquota "$shop" 8
permissions true true
# Browser fixture ready
permissions true false
denied alice "$review"
permissions false true
denied alice "$(request mailboxes "$point")"
denied partner "$review"
denied bob "$review"
touch /lab/disabled
denied alice "$review"
rm /lab/disabled
ctl alice "$review" | perl -MJSON::PP -0777 -ne '
 die if /password|other\@|Main Account/;
 my %d=map {$_->{Saved}{Address}=>$_} @{decode_json($_)->{Mailbox}{Accounts}};
 die unless keys(%d)==3 && $d{"shop\@example.test"}{Current}{Held} && $d{"shop\@example.test"}{Current}{QuotaMB}==8;
 die unless $d{"suspended\@example.test"}{Issue} && !$d{"suspended\@example.test"}{Revision};
 die unless $d{"receipts\@example.test"}{Saved}{QuotaMB}==16 && !$d{"receipts\@example.test"}{Current};'
denied alice "$(request download "$point" thebackup-mailboxes.json)"
chosen=$(selectbox alice receipts)
denied root "$chosen"
denied alice "$(printf '%s' "$chosen" | sed 's/"Confirm":true/"Confirm":false/')"
denied alice "$(printf '%s' "$chosen" | sed 's/receipts@/suspended@/')"
ln -s /home/bob/mail/example.test/other /home/alice/mail/example.test/receipts
denied alice "$chosen"
unlink /home/alice/mail/example.test/receipts
touch /lab/limited
denied alice "$chosen"
rm /lab/limited
limits true
ctl alice "$chosen" >/dev/null
touch /lab/disabled
limits false
waitjob Failed
rm /lab/disabled
test ! -e /home/alice/mail/example.test/receipts
echo 'PASS: feature revocation, per-actor consent, domain, suspension, quota and storage guards'
touch /lab/reject
ctl alice "$chosen" >/dev/null
waitjob Failed
rm /lab/reject
test ! -e /home/alice/mail/example.test/receipts
ctl alice "$chosen" >/dev/null
waitjob Completed
test "$(value MailboxCreated)" = 1
test "$(value CanUndo)" != 1
denied alice "$chosen"
checkquota "$target" 16
test "$(doveadm user -f uid "$target")" = "$(id -u alice)"
test "$(doveadm search -u "$target" all | wc -l)" = 0
denied alice "$(request prepareMail "$point" homedir/mail/example.test/receipts)"
permissions true true
save "$target" INBOX later
ctl alice "$(request prepareMail "$point" homedir/mail/example.test/receipts)" >/dev/null
waitjob Completed
mailjob=$(value ID)
test "$(value Messages)" = 1
ctl alice "$(request restoreMail "$mailjob" '' "$target" '' true)" >/dev/null
waitjob Completed
test "$(value Messages)" = 1
test "$(doveadm search -u "$target" all | wc -l)" = 2
doveadm -f json fetch -u "$target" 'hdr.subject' all | perl -0777 -ne 'die unless /keep/ && /later/'
if test -f /lab/mdbox; then test -d /home/alice/mail/example.test/receipts/storage;else test -d /home/alice/mail/example.test/receipts/cur;fi
echo 'PASS: mailbox recreated without welcome mail, fresh quota and Dovecot identity verified, restored and new deliveries preserved'
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Quota only","Scope":{"Parts":["mailboxes"]}}}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[0]{ID}')
capture=$(printf '{"Account":"alice","Action":"backup","PlanID":"%s"}' "$plan")
touch /lab/incomplete
ctl root "$capture" >/dev/null
waitjob Failed
rm /lab/incomplete
ctl root "$capture" >/dev/null
waitjob Completed
partial=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $p=decode_json($_)->{State}{Points}[0];die unless $p->{MailboxIndex} && $p->{Partial} && $p->{Files}==1;print $p->{ID}')
ctl alice "$(request mailboxReview "$partial")" >/dev/null
partner=$(ctl partner '{"Action":"status","Account":"alice"}')
[[ $partner != *"$partial"* && $partner != *"receipts@example.test"* && $partner != *MailboxIndex* ]]
chosen=$(selectbox alice shop)
touch /lab/full
denied alice "$chosen"
rm /lab/full
limits true
ctl alice "$chosen" >/dev/null
rm /lab/hold
limits false
waitjob Conflict
checkquota "$shop" 8
touch /lab/hold
ctl alice "$chosen" >/dev/null
waitjob Completed
checkquota "$shop" 32
test "$(value CanUndo)" = 1
undo=$(request undoMailbox "$(value ID)")
denied partner "$undo"
denied root "$undo"
test -s /var/lib/thebackup/*/mailboxundo-*
if grep -qE 'shop@example.test|receipts@example.test' /var/lib/thebackup/*/mailboxundo-*;then exit 1;fi
rm /lab/hold
ctl alice "$undo" >/dev/null
waitjob Conflict
checkquota "$shop" 32
touch /lab/hold
ctl alice "$undo" >/dev/null
waitjob Completed
checkquota "$shop" 8
denied alice "$undo"
touch /lab/clamp
ctl alice "$chosen" >/dev/null
waitjob Partial
test "$(value Unconfirmed)" = 1
checkquota "$shop" 6
rm /lab/clamp
# The mailbox holds more than its present quota allows. Restoring the larger one is
# a success, and only the way back is closed.
touch /lab/crowded
ctl alice "$(selectbox alice shop)" >/dev/null
waitjob Completed
rm /lab/crowded
checkquota "$shop" 32
test "$(value CanUndo)" != 1
denied alice "$(request undoMailbox "$(value ID)")"
# With the old directory detached, Dovecot can still know the login.
# Reject creation until both systems agree it is absent.
mv /home/alice/mail/example.test/receipts /lab/recovered
touch /lab/hide
new=$(selectbox alice receipts)
denied alice "$new"
sed -i '/^receipts@/d' /etc/dovecot/users
doveadm reload
sleep .4
rm /lab/hide
touch /lab/lost-ack
ctl alice "$new" >/dev/null
waitjob Partial
test "$(value Unconfirmed)" = 1
test "$(value MailboxCreated)" != 1
denied alice "$new"
checkquota "$target" 16
echo 'PASS: Dovecot and cPanel disagreement, stale undo and ambiguous creation acknowledgement'
test "$(doveadm search -u other@example.test all | wc -l)" = 1
if grep -R -qE 'Tb8!|password_hash|send_welcome_email' /var/lib/thebackup/*/state.json; then exit 1;fi
echo 'PASS: settings-only snapshot, encrypted quota undo, unchanged restrictions, conflict and clamped quota reporting'
