#!/bin/bash
# Real Linux Unix peers, actual CGI and isolated restic repositories.
set -euo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel && test ! -e /lab
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users /var/cpanel/suspended
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner stranger; do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
dest="$3/cpmove-$2/homedir/site"
mkdir -p "$dest"
echo "synthetic $2" >"$dest/index.php"
truncate -s 16777216 "$dest/large.bin"
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct
thebackup enrol alice /lab/store --reseller
thebackup enrol bob /lab/other
# Browser fixture ready
TEST_FACTOR_LAB=1 /suite -test.v -test.run '^TestFactorLinux$' -test.timeout=6m
