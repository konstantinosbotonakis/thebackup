#!/bin/bash
# These commands validate the package contract with test doubles. They
# cannot validate a real cPanel installation or systemd.
set -euo pipefail
test -f /.dockerenv
test ! -e /usr/local/cpanel
cpanel=/usr/local/cpanel
mkdir -p "$cpanel"/{scripts,bin,base/frontend/jupiter,whostmgr/docroot/{cgi,addon_plugins}} /etc/systemd/system /var/cpanel/apps
cat >/usr/local/bin/systemctl <<'SH'
#!/bin/sh
echo "$*" >> /tmp/service-log
SH
cat >"$cpanel/bin/register_appconfig" <<'SH'
#!/bin/sh
set -eu
grep -qx 'user=$authuser' "$1"
cp "$1" /var/cpanel/apps/thebackup.conf
SH
cat >"$cpanel/bin/unregister_appconfig" <<'SH'
#!/bin/sh
set -eu
test "$1" = /var/cpanel/apps/thebackup.conf
rm "$1"
SH
cat >"$cpanel/scripts/install_plugin" <<'SH'
#!/bin/sh
set -eu
test "$2" = --theme=jupiter
tar -xOf "$1" install.json | perl -MJSON::PP -0777 -ne 'exit 1 unless decode_json($_)->[0]{uri} eq "thebackup/index.live.pl"'
tar -xOf "$1" thebackup.svg | grep -q '<svg'
SH
cp "$cpanel/scripts/"{install_plugin,uninstall_plugin}
chmod +x /usr/local/bin/systemctl "$cpanel"/{bin,scripts}/*
cd /tmp
tar -xzf /bundle
cd thebackup-0.1.0
if ./install.sh /bin/false; then exit 1;fi
test ! -e /usr/local/thebackup
./install.sh /restic
test -s exim-incoming.conf
cmp exim-incoming.conf /packaging/exim-incoming.conf
test ! -e /var/lib/thebackup-incoming
test -x "$cpanel/base/frontend/jupiter/thebackup/index.live.pl"
test -x "$cpanel/whostmgr/docroot/cgi/addon_thebackup.cgi"
test "$(/usr/local/thebackup/thebackup version)" = 0.1.0
grep -q 'enable --now' /tmp/service-log
if ./install.sh /restic; then exit 1;fi
touch /etc/thebackup/keep /var/lib/thebackup/keep
./uninstall.sh
test -f /etc/thebackup/keep && test -f /var/lib/thebackup/keep
test ! -e /var/cpanel/apps/thebackup.conf
test ! -e "$cpanel/whostmgr/docroot/cgi/addon_thebackup.cgi"
test ! -e "$cpanel/base/frontend/jupiter/thebackup/index.live.pl"
echo 'PASS: installer contract, checksum, duplicate install, uninstall, data preservation'
