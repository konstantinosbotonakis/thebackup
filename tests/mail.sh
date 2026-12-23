#!/bin/bash
# Dovecot operates on synthetic local messages with all listeners disabled.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
cp /tests/dovecot.conf /etc/dovecot/dovecot.conf
for u in alice bob partner; do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
for local in shop receipts other; do
 u=alice
 if [[ $local = other ]];then u=bob;fi
 home="/home/$u/mail/example.test/$local"
 mkdir -p "$home"
 chown -R "$u:$u" "/home/$u/mail"
 extra=
 if [[ $local = receipts && ${RECEIPT_FORMAT:-maildir} = mdbox ]];then extra='userdb_mail_driver=mdbox userdb_mailbox_list_layout=fs';fi
 echo "$local@example.test::$(id -u "$u"):$(id -g "$u")::$home::$extra" >> /etc/dovecot/users
done
dovecot --version
dovecot -F &
mailpid=$!
trap 'kill "$mailpid"; tail -8 /tmp/dove.log' EXIT
for n in $(seq 80);do if test -S /run/dovecot/auth-userdb;then break;fi;sleep .1;done
shop=shop@example.test
target=receipts@example.test
save(){
 printf 'From: sender@example.test\nTo: %s\nSubject: %s\nMessage-Id: <%s@example.test>\n\nSynthetic %s.\n' "$1" "$3" "$3" "$3" | doveadm save -u "$1" -m "$2"
}
doveadm mailbox create -u "$shop" INBOX.Orders INBOX.Orders.Paid
save "$shop" INBOX invoice
save "$shop" INBOX reminder
save "$shop" INBOX.Orders pending
save "$shop" INBOX.Orders.Paid confirmed
save "$target" INBOX keep
if [[ ${RECEIPT_FORMAT:-maildir} = mdbox ]];then
 test -d /home/alice/mail/example.test/receipts/storage
else
 test -d /home/alice/mail/example.test/receipts/cur
fi
save other@example.test INBOX sibling
doveadm backup -u "$shop" -p mailbox_list_layout=fs mdbox:/home/alice/mail/example.test/removed
cat >/usr/local/cpanel/bin/whmapi1 <<'SH'
#!/usr/bin/perl
use strict;
use JSON::PP;
die unless join(" ",@ARGV) eq "--output=json --input=json uapi_cpanel";
my $p=decode_json(do { local $/; <STDIN> });
die unless $p->{'cpanel.user'} eq 'alice' && $p->{'cpanel.module'} eq 'Email' && $p->{'cpanel.function'} eq 'list_pops' && $p->{skip_main}==1;
my @data=map { +{email=>$_,suspended_login=>0} } ('shop@example.test','receipts@example.test','other@example.test');
push @data,{email=>'suspended@example.test',suspended_login=>1};
print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>1,errors=>undef,data=>\@data}}});
SH
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
dest="$3/cpmove-$2/homedir"
mkdir -p "$dest"
cp -a /home/alice/mail "$dest/mail"
ln -s /home/bob/mail/example.test/other "$dest/mail/example.test/alias"
SCRIPT
chmod 755 /usr/local/cpanel/{scripts/pkgacct,bin/whmapi1}
thebackup enrol alice /tmp/repo-alice --reseller
start_queue(){
 thebackup serve &
 pid=$!
 for i in $(seq 100); do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
start_queue
trap 'kill "$pid" "$mailpid";wait "$pid";tail -8 /tmp/dove.log' EXIT
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
denied(){ if ctl "$1" "$2" >/dev/null 2>&1;then echo 'Unexpected access';exit 1;fi; }
value(){ printf '%s' "$status" | FIELD=$1 perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{$ENV{FIELD}} // ""'; }
waitjob(){
 for n in $(seq 250); do
  status=$(ctl alice '{"Action":"status","Account":"alice"}')
  current=$(value State)
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]]; then echo "got $current instead of $1";exit 1;fi
  sleep .2
 done
 exit 1
}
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
