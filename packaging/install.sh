#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
cpanel=/usr/local/cpanel
bin=/usr/local/thebackup
whm=$cpanel/whostmgr/docroot
ui=$cpanel/base/frontend/jupiter/thebackup
[[ $EUID = 0 && $(uname -m) = x86_64 && -x $cpanel/bin/register_appconfig && -x $cpanel/scripts/install_plugin && -d $cpanel/base/frontend/jupiter ]]
# Check every destination before creating anything. A dangling symlink is
# occupied, even when the file it points to is missing.
for path in "$bin" "$ui" "$whm/cgi/addon_thebackup.cgi" "$whm/addon_plugins/thebackup.png" \
 /var/cpanel/apps/thebackup.conf /{etc,run,usr/lib,usr/local/lib}/systemd/system/thebackup.service{,.d};do
 if [[ -e $path || -L $path ]];then
  printf 'Installation stopped. Path already in use: %s\n' "$path" >&2
  exit 1
 fi
done
# Only a previous installation's private directories can be reused.
for path in /etc/thebackup /var/lib/thebackup;do
 if [[ -L $path || -e $path && ( ! -d $path || $(stat -c '%u:%a' "$path") != 0:700 ) ]];then
  printf 'Installation stopped. Check ownership and permissions on %s\n' "$path" >&2
  exit 1
 fi
done
sha256sum --check SHA256SUMS
# Vendor binaries remain separate from this MIT-licensed package.
restic=${1:?Supply the absolute path to the patched restic build from packaging/restic.sh}
[[ $restic = /* && -f $restic ]]
printf '%s  %s\n' '426c9f343d03c92593a9f22224faafe2d3ae6f1b6b217bedc6340cc27f4285c9' "$restic" | sha256sum --check --status
install -d -m 0755 "$bin" "$ui"
install -d -m 0700 /etc/thebackup /var/lib/thebackup
# Nobody else may read the program. Linux then also keeps other processes of the
# same user out of its memory, where a verified session is for a moment.
install -m 0711 thebackup "$bin/"
install -m 0755 "$restic" "$bin/restic"
install -m 0644 thebackup.conf plugin.tar.gz "$bin/"
install -m 0755 panel.pl "$whm/cgi/addon_thebackup.cgi"
install -m 0755 panel.pl "$ui/index.live.pl"
install -m 0644 thebackup.png "$whm/addon_plugins/thebackup.png"
install -m 0644 thebackup.service /etc/systemd/system/
"$cpanel/bin/register_appconfig" "$bin/thebackup.conf"
"$cpanel/scripts/install_plugin" "$bin/plugin.tar.gz" --theme=jupiter
# Record the installed files, including the registration written by cPanel.
# Keep the manifest outside customer data and independent of the build folder.
(
 umask 077
 sha256sum "$bin"/{thebackup,restic,thebackup.conf,plugin.tar.gz} "$whm/cgi/addon_thebackup.cgi" \
  "$whm/addon_plugins/thebackup.png" "$ui/index.live.pl" /etc/systemd/system/thebackup.service \
  /var/cpanel/apps/thebackup.conf >"$bin/installed.sha256"
)
systemctl daemon-reload
systemctl enable --now thebackup.service
systemctl is-active --quiet thebackup.service
