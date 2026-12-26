#!/bin/bash
# Real Maildir++ and mdbox. All messages and accounts belong to the fixture.
export RECEIPT_FORMAT=mdbox
source /tests/mail-lab.sh
trap 'echo "mail exclusion assertion failed at line $LINENO"' ERR
root=/home/alice/mail
for address in "$shop" "$target";do
 for name in Trash Trash.sub Trash.sub.deep Junk Spam dRaFt Drafts;do
  doveadm mailbox create -u "$address" -s "INBOX.$name"
  save "$address" "INBOX.$name" "exclude-content-$name"
 done
 for name in Spamhaus Archive Archive.Trash 'Sales\2020';do
  doveadm mailbox create -u "$address" -s "INBOX.$name"
  save "$address" "INBOX.$name" "keep-content-$name"
 done
 doveadm flags add -u "$address" '\Seen \Flagged' mailbox INBOX.Spamhaus ALL
done
mkdir -p "$root"/{.Trash/cur,cur,new,tmp}
echo exclude-content-default >"$root/.Trash/cur/trash"
echo keep-system-mail >"$root/cur/system"
echo keep-cache >"$root/example.test/shop/maildirsize"
chown -R alice:alice "$root"
fingerprint(){ find "$root" -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum; }
before=$(fingerprint)
# Browser fixture ready
ctl root '{"Account":"alice","Action":"policy","MailRecovery":true}' >/dev/null
denied alice '{"Account":"alice","Action":"savePlan","Plan":{"Name":"Bad","Scope":{"Parts":["mail"],"ExcludeJunk":true}}}'
denied root '{"Account":"alice","Action":"savePlan","Plan":{"Name":"No messages","Scope":{"Parts":["mailboxes"],"ExcludeJunk":true}}}'
plan=$(ctl root '{"Account":"alice","Action":"savePlan","Plan":{"Name":"No junk","Scope":{"Parts":["account"],"ExcludeJunk":true,"Format":"tar.gz"}}}' | perl -MJSON::PP -0777 -ne 'my $p=decode_json($_)->{State}{Plans}[0];die unless $p->{Scope}{ExcludeJunk};print $p->{ID}')
job=$(printf '{"Action":"backup","Account":"alice","PlanID":"%s"}' "$plan")
# Processes of the account look for the private folder in every running program.
cat >/tmp/spy.pl <<'PL'
my $end = time + 60;
while (time < $end && !-e '/tmp/spy-stop') {
 for my $fd (glob '/proc/[0-9]*/fd/3') {
  next unless -d "$fd/output" || -d "$fd/source";
  open my $f, '>', '/tmp/spy-reached'; close $f;
  mkdir "$fd/output/planted"; exit;
 }
}
PL
chmod 644 /tmp/spy.pl
for i in 1 2 3;do su -s /bin/sh alice -c 'perl /tmp/spy.pl' 2>/dev/null & done
sleep 1
ctl root "$job" >/dev/null
waitjob Completed
touch /tmp/spy-stop
if test -e /tmp/spy-reached;then echo 'A process of the account reached the private mail folder';exit 1;fi
echo 'PASS: processes of the account cannot reach the private mail folder'
point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'my $p=decode_json($_)->{State}{Points}[0];die unless $p->{Partial} && $p->{ExcludeJunk} && !$p->{Account};print $p->{ID}')
test "$(fingerprint)" = "$before"
test "$(doveadm search -u other@example.test all | wc -l)" = 1
archive=$(thebackup archive alice "$point")
test "$(basename "$archive")" = partial-alice.tar.gz
mkdir -p /lab/unpack
tar -xzf "$archive" -C /lab/unpack
tree=$(thebackup recover alice "$point")
for base in "$tree" /lab/unpack/partial-alice;do
 mail="$base/homedir/mail"
 test ! -e "$mail/.Trash"
 test "$(cat "$mail/cur/system")" = keep-system-mail
 test ! -e "$mail/example.test/shop/maildirsize"
 # A body can survive in a shared mdbox storage file even when the folder is gone.
 if grep -raFl 'exclude-content-' "$mail";then exit 1;else test $? = 1;fi
 for user in shop receipts; do
  box="$mail/example.test/$user"
  grep -q '^Spamhaus$' "$box/subscriptions"
  grep -q $'^Archive\tTrash$' "$box/subscriptions"
  if grep -Ei '^(spam|junk|trash|drafts?)([[:space:]]|$)' "$box/subscriptions";then exit 1;fi
  grep -raFl 'keep-content-Archive.Trash' "$box" >/dev/null
  grep -raFl 'keep-content-Spamhaus' "$box" >/dev/null
 done
done
test ! -e "$root/example.test/shop/Trash"
test -d "$root/example.test/shop/.Trash"
test -d "$root/example.test/receipts/mailboxes/Trash"
test ! -e "$tree/homedir/mail/example.test/receipts/mailboxes/Trash"
echo 'PASS: filtered archive and snapshot omit raw message bodies, subscriptions and folder indexes while keeping neighbouring folders and system mail'
for user in shop receipts; do
 ctl alice "$(printf '{"Account":"alice","Action":"prepareMail","ID":"%s","Path":"homedir/mail/example.test/%s"}' "$point" "$user")" >/dev/null
 waitjob Completed
 preview=$(value ID)
 count=8
 if [[ "$user" == receipts ]];then count=5;fi
 test "$(value Messages)" = "$count"
 ctl alice "$(printf '{"Account":"alice","Action":"restoreMail","ID":"%s","Target":"%s"}' "$preview" "$target")" >/dev/null
 waitjob Completed
 folder=$(value Result)
 test "$(doveadm search -u "$target" mailbox "$folder.*" | wc -l)" = "$count"
 test "$(doveadm search -u "$target" mailbox "$folder.Spamhaus" SEEN FLAGGED | wc -l)" = 1
 test "$(doveadm search -u "$target" mailbox "$folder.Archive.Trash" all | wc -l)" = 1
done
echo 'PASS: Dovecot restored both formats and retained flags and a nested folder named Trash'
refuse(){
 ctl root "$job" >/dev/null
 waitjob Failed
 [[ $(value Problem) = *"mail folder exclusions"* ]]
 test "$(thebackup points alice | perl -MJSON::PP -0777 -ne 'print scalar @{decode_json($_)}')" = 1
 test -z "$(find /var/lib/thebackup -name 'capture-*' -print -quit)"
 test "$(doveadm search -u other@example.test all | wc -l)" = 1
}
touch /lab/bad-link
refuse
rm /lab/bad-link
echo 'PASS: foreign symlink in mdbox blocked publication and left no capture workspace'
# Damage only the private synthetic package produced for this invocation.
before=$(fingerprint)
printf '%s\n' 'truncate -s 0 "$dest/mail/example.test/receipts/storage/m.1"' >>/usr/local/cpanel/scripts/pkgacct
refuse
test "$(fingerprint)" = "$before"
echo 'PASS: truncated mdbox data stopped publication without changing the source mailbox'
