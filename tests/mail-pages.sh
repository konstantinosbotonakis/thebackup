#!/bin/bash
# Keep the offline-engine and storage-policy checks inside a fresh lab.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
source /tests/mail-lab.sh
touch /lab/page /lab/large
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
point=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
ctl root '{"Action":"policy","Account":"alice","MailboxRecovery":true,"MailboxRestrictions":true}' >/dev/null
page(){
 local request before
 request=$(printf '{"Action":"mailboxReview","Account":"alice","ID":"%s","Paged":true,"Search":"%s","Cursor":%s}' "$point" "$1" "$2")
 before=$(date +%s%3N)
 printf %s "$request" |su -s /bin/sh alice -c "REMOTE_USER=alice REQUEST_METHOD=POST SERVER_PROTOCOL=HTTP/1.1 HTTP_HOST=lab.example HTTPS=on HTTP_ORIGIN=https://lab.example HTTP_X_THEBACKUP=1 CONTENT_LENGTH=${#request} CONTENT_TYPE=application/json /usr/local/thebackup/thebackup panel" >/lab/response
 elapsed=$(( $(date +%s%3N)-before ))
 EXPECTED="$3" SIZE="$4" REQUIRE="$5" perl -MJSON::PP -0777 -ne '
 my (undef,$body)=split /\r?\n\r?\n/,$_,2;
 my $r=decode_json($body)->{Mailbox};
 die unless $r->{Total}==$ENV{EXPECTED} && @{$r->{Accounts}}==$ENV{SIZE};
 die unless !$ENV{REQUIRE} || $r->{Accounts}[0]{Saved}{Address} eq $ENV{REQUIRE};
 die unless length($body)<40000;
 ' /lab/response
 echo "PASS: $4 of $3 entries, offset $2, CGI: $elapsed ms, $(wc -c </lab/response) bytes"
}
page '' 0 10000 50 receipts@example.test
page '' 9950 10000 50 ''
page TEAM9997@ 0 1 1 team9997@example.test
page '' 0 10000 50 receipts@example.test
test -z "$(find /home/alice/mail/example.test -name 'team*' -print -quit)"
# Simulate deleted addresses after warming the immutable inventory.
rm /lab/page
review=$(printf '{"Action":"mailboxReview","Account":"alice","ID":"%s","Paged":true,"Search":"team9997"}' "$point")
restore=$(ctl alice "$review" | POINT="$point" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Mailbox}{Accounts}[0];
 die unless $d->{Restrictions}{After}{Login};
 print encode_json({Action=>"restoreMailbox",Account=>"alice",ID=>$ENV{POINT},Target=>$d->{Saved}{Address},
 Mailbox=>{Confirm=>JSON::PP::true,Restrictions=>JSON::PP::true,Revision=>$d->{Restrictions}{Revision}}});')
# The server can read an immutable preview, but cannot reuse it to change a mailbox.
mv /usr/local/thebackup/restic /lab/engine
ctl alice "$review" >/dev/null
denied alice "$restore"
denied root "$review"
denied bob "$review"
denied alice "$(printf '{"Action":"mailboxReview","Account":"alice","ID":"%s"}' "$point")"
test ! -e /home/alice/mail/example.test/team9997
touch /lab/disabled
denied alice "$review"
rm /lab/disabled
touch /lab/hold
ctl alice "$(printf '{"Action":"mailboxReview","Account":"alice","ID":"%s","Paged":true,"Search":"shop@"}' "$point")" | perl -MJSON::PP -0777 -ne 'die unless decode_json($_)->{Mailbox}{Accounts}[0]{Current}{Held}'
binding=$(printf '"/tmp/repo-alice"'|sha256sum|cut -d' ' -f1)
printf '{"lab":{"Name":"lab","Mode":"disabled","Backend":"local","Binding":"%s"}}' "$binding" >/etc/thebackup/storage-policies
chmod 600 /etc/thebackup/storage-policies
denied alice "$review"
rm /etc/thebackup/storage-policies
ctl alice "$review" >/dev/null
echo 'PASS: cached previews rechecked live holds, feature grants and disabled storage. No cross-actor use or cached write approval.'
sleep 46
denied alice "$review"
mv /lab/engine /usr/local/thebackup/restic
ctl alice "$review" >/dev/null
echo 'PASS: mailbox preview expired and reopened the encrypted inventory'
