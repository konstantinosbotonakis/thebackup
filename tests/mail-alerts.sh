#!/bin/bash
# A failed backup is reported through a real Exim, with the service limited the
# way its systemd unit limits it.
set -Eeuo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/{users,suspended}
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup;cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
adduser -D zoe;chmod 1777 /var/mail
printf '#!/bin/sh\nexit 1\n' >/usr/local/cpanel/scripts/pkgacct;chmod 755 /usr/local/cpanel/scripts/pkgacct
for u in alice bob carol;do
 adduser -D "$u";printf 'USER=%s\nDNS=%s.example.test\nSTARTDATE=123\nOWNER=root\n' "$u" "$u" >"/var/cpanel/users/$u"
 thebackup enrol "$u" "/tmp/store-$u" >/dev/null
done
limits=()
if grep -Eq '^NoNewPrivileges=(yes|true|on|1)' /packaging/thebackup.service;then limits=(setpriv --no-new-privs);fi
start(){
 rm -f /run/thebackup/panel.sock
 "${limits[@]}" thebackup serve 2>>/tmp/service.log &
 pid=$!
 for i in $(seq 100);do if test -S /run/thebackup/panel.sock;then return;fi;sleep .1;done
 return 1
}
trap 'echo "failed at line $LINENO: $BASH_COMMAND";tail -n 5 /tmp/service.log;tail -n 5 /var/log/exim/mainlog' ERR
trap 'kill "$pid" 2>/dev/null||:' EXIT
start
ctl(){ printf '%s' "$1"|thebackup ctl; }
# Alerts of one account are limited, so each check has its own.
fail(){
 ctl "{\"Action\":\"policy\",\"Account\":\"$1\",\"AlertEmail\":\"zoe@lab.example.test\"}" >/dev/null
 ctl "{\"Action\":\"backup\",\"Account\":\"$1\"}" >/dev/null
 for i in $(seq 100);do
  if ctl "{\"Action\":\"status\",\"Account\":\"$1\"}"|perl -MJSON::PP -0777 -ne 'exit(decode_json($_)->{State}{Jobs}[0]{State} ne "Failed")';then return;fi
  sleep .1
 done
 return 1
}
fail alice
for i in $(seq 100);do if test -s /var/mail/zoe;then break;fi;sleep .1;done
test "$(grep -c '^Subject: TheBackup needs attention for alice' /var/mail/zoe)" = 1
grep -q '^To: zoe@lab.example.test' /var/mail/zoe
test "$(grep -c alice /var/mail/zoe)" -ge 2
test "$(exim -bpc 2>/dev/null)" = 0
if grep 'unable to set\|Frozen' /var/log/exim/mainlog;then exit 1;fi
echo 'PASS: a real mail server delivers the alert at once'

mv /etc/exim/exim.conf /etc/exim/away
fail bob
for i in $(seq 50);do if grep -q 'alert delivery failed' /tmp/service.log;then break;fi;sleep .1;done
grep -Eq 'alert delivery failed: exit status [0-9]+: .*configuration file' /tmp/service.log
echo 'PASS: the log says why the mail server refused'
mv /etc/exim/away /etc/exim/exim.conf
fail bob
for i in $(seq 100);do if grep -q 'attention for bob' /var/mail/zoe;then break;fi;sleep .1;done
test "$(grep -c '^Subject: TheBackup needs attention for bob' /var/mail/zoe)" = 1
fail bob
fail alice
sleep 1
test "$(grep -c '^Subject: TheBackup needs attention for' /var/mail/zoe)" = 2
echo 'PASS: an alert that was not sent does not silence the next one, a sent one does'

# A full disk refuses even temporary files. The alert goes out without them.
kill "$pid";wait "$pid"||:
export TMPDIR=/missing
start
unset TMPDIR
fail carol
for i in $(seq 100);do if grep -q 'attention for carol' /var/mail/zoe;then break;fi;sleep .1;done
grep -q '^Subject: TheBackup needs attention for carol' /var/mail/zoe
echo 'PASS: an alert needs no temporary file'
