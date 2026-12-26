#!/bin/bash
source /tests/mail-lab.sh
touch /lab/alias
# An older Greek mail program, and folder names that Dovecot reads as patterns.
old=/home/alice/mail/example.test/_info
number=0
for folder in '' '.Offers 50%' '.Offers 500' '.-Why?' '.Sales\2020';do
 mkdir -p "$old/$folder"/{cur,new,tmp}
 number=$((number+1))
 printf 'From: =?windows-1253?Q?=C3=E9=FE=F1=E3=EF=F2?= <g@example.test>\nSubject: =?iso-8859-7?B?1Ons7+v84+nv?= %s\n\nSynthetic\n' "$number" >"$old/$folder/cur/170406720$number.M$number.lab:2,S"
done
chown -R alice:alice "$old"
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
ctl alice "$(request prepareMail "$point" homedir/mail/example.test/_info)" >/dev/null
waitjob Completed
greek=$(value ID)
test "$(value Messages)" = 5
ctl alice "$(printf '{"Action":"mailMessages","Account":"alice","ID":"%s","Folder":"Offers 50%%","Search":"ΤΙΜΟΛ"}' "$greek")" | perl -MJSON::PP -0777 -ne '
 use utf8;my @m=@{decode_json($_)->{Page}{Messages}};
 die unless @m==1 && $m[0]{Subject} eq "Τιμολόγιο 2" && $m[0]{From}=~/^Γιώργος /;'
for folder in 'Offers 50%' '-Why?' 'Sales\\2020';do
 ctl alice "$(request restoreMail "$greek" '' "$target" "$folder")" >/dev/null
 waitjob Completed
 test "$(value Messages)" = 1
 test "$(doveadm search -u "$target" mailbox "$(value Result).*" | wc -l)" = 1
done
ctl alice "$(request restoreMail "$greek" '' "$target")" >/dev/null
waitjob Completed
test "$(value Messages)" = 5
rm /var/lib/thebackup/*/maildata-"$greek" # Only three prepared mailboxes may wait at a time.
echo 'PASS: Greek subjects in older encodings and folders named like patterns'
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
doveadm expunge -u "$target" mailbox "$folder.Orders" ALL
ctl alice "$(request restoreMail "$preview" '' "$target")" >/dev/null
waitjob Completed
test "$(doveadm search -u "$target" mailbox "$folder.*" | wc -l)" = 4
sed -i '/^receipts@/s/size=16M/size=1K/' /etc/dovecot/users
doveadm reload
sleep .4
ctl alice "$(request restoreMail "$preview" '' "$target" INBOX)" >/dev/null
waitjob Failed
[[ $(value Problem) = *'account limits in cPanel'* ]]
sed -i '/^receipts@/s/size=1K/size=16M/' /etc/dovecot/users
doveadm reload
sleep .4
ctl alice "$(request restoreMail "$preview" '' "$target" INBOX)" >/dev/null
waitjob Completed
test "$(value Messages)" = 2
echo 'PASS: a copy that stopped in a full mailbox is finished later'
echo 'PASS: whole mdbox mailbox into separate folder with nested messages verified, original and sibling unchanged'

source /tests/mailbox-recovery.sh
