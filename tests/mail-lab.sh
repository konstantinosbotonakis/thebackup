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
mkdir -m 700 /lab
if [[ ${RECEIPT_FORMAT:-maildir} = mdbox ]];then touch /lab/mdbox;fi
sed -i '/^shop@/s/$/ userdb_quota_storage_size=32M/; /^receipts@/s/$/ userdb_quota_storage_size=16M/' /etc/dovecot/users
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
# On cPanel, Dovecot remembers for an hour that an address does not exist. It
# does not do that for the password file used here.
mv /usr/bin/doveadm /usr/bin/doveadm.real
cat >/usr/bin/doveadm <<'SCRIPT'
#!/bin/sh
for last;do :;done
case " $* " in
 *' auth cache flush '*) rm -f "/lab/unknown-$last";;
 *) for word;do if test -e "/lab/unknown-$word";then echo "$word doesn't exist" >&2;exit 67;fi;done;;
esac
/usr/bin/doveadm.real "$@"
code=$?
case " $* " in *' user '*) if test $code = 67;then touch "/lab/unknown-$last";fi;;esac
exit $code
SCRIPT
chmod 755 /usr/bin/doveadm
cp /tests/whm-mailboxes.pl /usr/local/cpanel/bin/whmapi1
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
dest="${!#}/cpmove-alice/homedir"
mkdir -p "$dest"
cp -a /home/alice/mail "$dest/mail"
if test -f /lab/alias; then ln -s /home/bob/mail/example.test/other "$dest/mail/example.test/alias";fi
if test -f /lab/bad-link; then ln -s /home/bob/mail/example.test/other "$dest/mail/example.test/receipts/storage/foreign";fi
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
  if [[ $current != Queued && $current != Running ]]; then echo "got $current instead of $1 $(value Problem)";exit 1;fi
  sleep .2
 done
 exit 1
}
