#!/bin/bash
# One account opens as many connections as it can. Everybody else must still be
# able to work, and the service must recover at once.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
ln -s /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob demo;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=root\n' >"/var/cpanel/users/$u"
 thebackup enrol "$u" "/tmp/$u-store" >/dev/null
done
adduser -D stranger
(ulimit -n 4096;exec thebackup serve) 2>/tmp/log &
trap 'kill $(jobs -p) 2>/dev/null;wait' EXIT
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c 'timeout 5 /usr/local/thebackup/thebackup ctl'; }
for i in $(seq 100);do if ctl root '{"Action":"list"}' >/dev/null 2>&1;then break;fi;sleep .1;done
pid=$(pgrep -f 'thebackup serve' | tail -1)
files(){ ls "/proc/$pid/fd" | wc -l; }
before=$(files)
cat >/tmp/hold.pl <<'PL'
use IO::Socket::UNIX;
my @open;
my $end = time + 12;
while (time < $end) {
 my $s = IO::Socket::UNIX->new(Peer => '/run/thebackup/panel.sock');
 if ($s) { push @open, $s; shift @open if @open > 900 } else { select undef, undef, undef, .01 }
}
PL
chmod 644 /tmp/hold.pl
for u in alice alice alice stranger stranger stranger;do su -s /bin/sh "$u" -c 'ulimit -n 1024;perl /tmp/hold.pl' & done
sleep 3
for i in $(seq 10);do
 ctl root '{"Action":"list"}' >/dev/null
 ctl bob '{"Action":"list"}' | grep -q '"Name":"bob"'
 test "$(files)" -lt $((before+120))
done
if grep -q 'too many open files' /tmp/log;then exit 1;fi
echo 'PASS: two users with thousands of connections did not stop the administrator or another account'
sleep 11
for i in $(seq 50);do if test "$(files)" -le $((before+4));then break;fi;sleep .1;done
test "$(files)" -le $((before+4))
ctl alice '{"Action":"list"}' | grep -q '"Name":"alice"'
echo 'PASS: closed connections are given back'
echo DEMO=1 >>/var/cpanel/users/demo
if ctl demo '{"Action":"list"}' >/dev/null 2>&1;then exit 1;fi
ctl root '{"Action":"status","Account":"demo"}' >/dev/null
echo 'PASS: a demo account cannot reach its backups, the administrator can'
