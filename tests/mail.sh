#!/bin/bash
source /tests/mail-lab.sh
touch /lab/alias
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
request(){ printf '{"Account":"alice","Action":"%s","ID":"%s","Path":"%s","Target":"%s","Folder":"%s","Merge":%s}' "$1" "$2" "${3:-}" "${4:-}" "${5:-}" "${6:-false}"; }
policy(){ ctl root "$(printf '{"Account":"alice","Action":"policy","MailRecovery":%s}' "$1")" >/dev/null; }
denied alice "$(request mailboxes "$point")"
policy true
denied partner "$(request mailboxes "$point")"
denied bob "$(request mailboxes "$point")"
boxes=$(ctl alice "$(request mailboxes "$point")")
[[ $boxes = *shop@example.test* && $boxes = *removed@example.test* && $boxes != *alias@example.test* ]]
denied alice "$(request prepareMail "$point" homedir/mail/../etc)"
denied alice "$(request prepareMail "$point" homedir/mail/example.test/shop/cur)"
prepare(){
 ctl alice "$(request prepareMail "$point" "homedir/mail/example.test/$1")" >/dev/null
 waitjob Completed
 preview=$(value ID)
 test "$(value Messages)" = 4
 review=$(ctl alice "$(request mailReview "$preview")")
 [[ $review = *"$2"* && $review = *Orders* && $review != *suspended@example.test* ]]
}
prepare shop maildir
denied partner "$(request mailReview "$preview")"
denied alice "$(request restoreMail "$preview" '' '*@example.test')"
denied alice "$(request restoreMail "$preview" '' missing@example.test)"
denied alice "$(request restoreMail "$preview" '' "$target" '*')"
denied alice "$(request restoreMail "$preview" '' "$target" Absent)"
policy false
denied alice "$(request restoreMail "$preview" '' "$target")"
policy true
ctl alice "$(request restoreMail "$preview" '' other@example.test)" >/dev/null
waitjob Failed
kill "$pid";wait "$pid"
start_queue
lookup=$(printf '{"Action":"mailMessages","Account":"alice","ID":"%s","Folder":"INBOX","Search":"voic"}' "$preview")
denied partner "$lookup"
denied bob "$lookup"
page=$(ctl alice "$lookup")
[[ $page = *invoice* && $page != *reminder* && $page != *Synthetic* ]]
key=$(printf %s "$page" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Page}{Messages}[0]{Key}')
test "${#key}" = 64
one=$(printf '{"Action":"restoreMail","ID":"%s","Account":"alice","Folder":"INBOX","Target":"%s","MessageKey":"%s"}' "$preview" "$target" "$key")
ctl alice "$one" >/dev/null
waitjob Completed
test "$(value Messages)" = 1
folder=$(value Result)
test "$(doveadm search -u "$target" mailbox "$folder.INBOX" | wc -l)" = 1
doveadm -f json fetch -u "$target" 'hdr.subject' mailbox "$folder.INBOX" | grep -q invoice
if grep -R -E 'invoice|reminder|sender@example.test' /var/lib/thebackup/*/state.json; then exit 1;fi
echo 'PASS: private header search and individual message recovery'
ctl alice "$(request restoreMail "$preview" '' "$target" Orders)" >/dev/null
waitjob Completed
folder=$(value Result)
test "$(value Messages)" = 1
doveadm -f json fetch -u "$target" 'hdr.subject' mailbox "$folder.Orders" | grep -q pending
ctl alice "$(request restoreMail "$preview" '' "$target" Orders)" >/dev/null
waitjob Completed
test "$(value Reused)" = 1
test "$(doveadm search -u "$target" mailbox "$folder.Orders" | wc -l)" = 1
save "$target" "$folder.Orders" changed
ctl alice "$(request restoreMail "$preview" '' "$target" Orders)" >/dev/null
waitjob Conflict
test "$(doveadm search -u "$target" mailbox "$folder.Orders" | wc -l)" = 2
echo 'PASS: Maildir folder selection, repeat import, modified destination guard, UID and owner enforcement'
denied alice "$(request restoreMail "$preview" '' "$target" '' true)"
doveadm expunge -u "$shop" mailbox INBOX ALL
doveadm expunge -u "$shop" mailbox INBOX.Orders ALL
save "$shop" INBOX newer
ctl alice "$(request restoreMail "$preview" '' "$shop" '' true)" >/dev/null
waitjob Completed
test "$(value Messages)" = 3
test "$(doveadm search -u "$shop" all | wc -l)" = 5
doveadm -f json fetch -u "$shop" 'hdr.subject' mailbox INBOX | grep -q newer
doveadm -f json fetch -u "$shop" 'hdr.subject' mailbox INBOX | grep -q invoice
ctl alice "$(request restoreMail "$preview" '' "$shop" '' true)" >/dev/null
waitjob Completed
test "$(value Reused)" = 1
test "$(doveadm search -u "$shop" all | wc -l)" = 5
echo 'PASS: merge recovered only three missing messages, preserved newer mail and skipped duplicates'
prepare removed mdbox
ctl alice "$(request restoreMail "$preview" '' "$target")" >/dev/null
waitjob Completed
folder=$(value Result)
test "$(value Messages)" = 4
test "$(doveadm search -u "$target" mailbox "$folder.*" | wc -l)" = 4
doveadm -f json fetch -u "$target" 'hdr.subject' mailbox "$folder.Orders.Paid" | grep -q confirmed
test "$(doveadm search -u "$target" mailbox INBOX | wc -l)" = 1
test "$(doveadm search -u other@example.test all | wc -l)" = 1
test "$(doveadm search -u "$shop" all | wc -l)" = 5
test -z "$(find /tmp -maxdepth 1 -name 'thebackup-mail-*' -print -quit)"
echo 'PASS: whole mdbox mailbox into separate folder with nested messages verified, original and sibling unchanged'

source /tests/mailbox-recovery.sh
