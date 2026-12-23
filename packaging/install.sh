#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
cpanel=/usr/local/cpanel
bin=/usr/local/thebackup
whm=$cpanel/whostmgr/docroot
ui=$cpanel/base/frontend/jupiter/thebackup
[[ $EUID = 0 && $(uname -m) = x86_64 && -x $cpanel/bin/register_appconfig && -x $cpanel/scripts/install_plugin && -d $cpanel/base/frontend/jupiter ]]
[[ ! -e $bin && ! -e $ui && ! -e $whm/cgi/addon_thebackup.cgi && ! -e /var/cpanel/apps/thebackup.conf && ! -e /etc/systemd/system/thebackup.service ]]
sha256sum --check SHA256SUMS
# Vendor binaries remain separate from this MIT-licensed package.
restic=${1:?Supply the absolute path to the official restic 0.20.0 linux_amd64 binary}
[[ $restic = /* && -f $restic ]]
printf '%s  %s\n' 'c109579d3a1a4d26094bef5400ac5645fceb1043414c05f51b8fb48272001c72' "$restic" | sha256sum --check --status
install -d -m 0755 "$bin" "$ui"
install -d -m 0700 /etc/thebackup /var/lib/thebackup
install -m 0755 thebackup "$bin/"
install -m 0755 "$restic" "$bin/restic"
install -m 0644 thebackup.conf plugin.tar.gz "$bin/"
install -m 0755 panel.pl "$whm/cgi/addon_thebackup.cgi"
install -m 0755 panel.pl "$ui/index.live.pl"
install -m 0644 thebackup.png "$whm/addon_plugins/thebackup.png"
install -m 0644 thebackup.service /etc/systemd/system/
"$cpanel/bin/register_appconfig" "$bin/thebackup.conf"
"$cpanel/scripts/install_plugin" "$bin/plugin.tar.gz" --theme=jupiter
systemctl daemon-reload
systemctl enable --now thebackup.service
systemctl is-active --quiet thebackup.service
