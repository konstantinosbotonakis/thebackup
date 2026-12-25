#!/bin/bash
set -euo pipefail
[[ $EUID = 0 ]]
cpanel=/usr/local/cpanel
bin=/usr/local/thebackup
manifest=$bin/installed.sha256
refuse(){
 echo "Removal stopped. Check the installed files against the original package and WHM registration." >&2
 exit 1
}
# Check the complete installation before stopping the service. A symlink
# could point to a different plugin even if the contents happen to match.
[[ ! -L $bin && ! -L $cpanel/base/frontend/jupiter/thebackup && -f $manifest && ! -L $manifest && -O $manifest ]] || refuse
[[ $(stat -c '%a' "$manifest") = 600 && $(wc -l <"$manifest") -ge 9 ]] || refuse
while read -r hash path;do
 [[ -f $path && ! -L $path ]] || refuse
done <"$manifest"
sha256sum --check --strict --status "$manifest" || refuse
systemctl disable --now thebackup.service
# The icon follows one setting per account. Take back only what TheBackup set.
for user in /var/cpanel/users/*;do
 if grep -qx 'FEATURE-THEBACKUP=1' "$user";then
  "$cpanel/bin/whmapi1" --output=json remove_override_features_for_user "user=${user##*/}" 'features=["thebackup"]' | grep -Eq '"result": ?1' ||
   printf 'Could not remove the icon setting of %s. It has no effect without the plugin.\n' "${user##*/}" >&2
 fi
done
"$cpanel/scripts/uninstall_plugin" "$bin/plugin.tar.gz" --theme=jupiter
rm -f -- "$cpanel/whostmgr/docroot/cgi/addon_thebackup.cgi" "$cpanel/whostmgr/docroot/addon_plugins/thebackup.png" "$cpanel/base/frontend/jupiter/thebackup/index.live.pl" /etc/systemd/system/thebackup.service
rm -f -- "$manifest" "$bin/thebackup" "$bin/restic" "$bin/thebackup.conf" "$bin/plugin.tar.gz" "$bin/uninstall.sh"
rm -rf -- "$bin/previous"
"$cpanel/bin/unregister_appconfig" /var/cpanel/apps/thebackup.conf
rmdir -- "$bin" "$cpanel/base/frontend/jupiter/thebackup"
systemctl daemon-reload
echo 'Repositories, configuration, keys and recovery data have been retained.'
