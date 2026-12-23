#!/bin/bash
set -euo pipefail
[[ $EUID = 0 ]]
cpanel=/usr/local/cpanel
bin=/usr/local/thebackup
systemctl disable --now thebackup.service
"$cpanel/scripts/uninstall_plugin" "$bin/plugin.tar.gz" --theme=jupiter
rm -f -- "$cpanel/whostmgr/docroot/cgi/addon_thebackup.cgi" "$cpanel/whostmgr/docroot/addon_plugins/thebackup.png" "$cpanel/base/frontend/jupiter/thebackup/index.live.pl" /etc/systemd/system/thebackup.service
rm -f -- "$bin/thebackup" "$bin/restic" "$bin/thebackup.conf" "$bin/plugin.tar.gz"
"$cpanel/bin/unregister_appconfig" /var/cpanel/apps/thebackup.conf
rmdir -- "$bin" "$cpanel/base/frontend/jupiter/thebackup"
systemctl daemon-reload
echo 'Repositories, configuration, keys and recovery data have been retained.'
