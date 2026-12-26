#!/bin/bash
# Remove the program and its pages. Settings, keys and backups stay. Run it
# again after an interruption.
set -euo pipefail
umask 022
cpanel=/usr/local/cpanel
bin=/usr/local/thebackup
whm=$cpanel/whostmgr/docroot
ui=$cpanel/base/frontend/jupiter/thebackup
unit=/etc/systemd/system/thebackup.service
app=/var/cpanel/apps/thebackup.conf
manifest=$bin/installed.sha256
marker=$bin/unfinished
stop(){ printf '%s\n' "$@" >&2;exit 1; }
refuse(){ stop 'Removal stopped. Check the installed files against the original package and WHM registration.'; }
[[ $EUID = 0 ]] || stop 'Run this as root.'
exec 9>/run/thebackup-install.lock
flock -n 9 || stop 'TheBackup is being installed or removed right now. Try again when that is done.'
again=
if [[ -d $bin && ! -L $bin && -z $(ls -A "$bin") ]];then again=remove
elif [[ -d $bin && ! -L $bin && -f $marker && ! -L $marker ]];then
 again=$(<"$marker")
 [[ $again = remove ]] || stop 'An installation did not finish. Run install.sh again before you remove TheBackup.'
fi
# Check the complete installation before stopping the service. A symlink
# could point to a different plugin even if the contents happen to match. When
# an earlier removal was interrupted, only files that are still here count.
[[ ! -L $bin && ! -L $ui ]] || refuse
if [[ -z $again || -e $manifest ]];then
 [[ -f $manifest && ! -L $manifest && -O $manifest && $(stat -c '%a' "$manifest") = 600 && $(wc -l <"$manifest") -ge 9 ]] || refuse
 while read -r hash path;do
  if [[ -n $again && ! -e $path && ! -L $path ]];then continue;fi
  [[ -f $path && ! -L $path && $(sha256sum "$path") = "$hash "* ]] || refuse
 done <"$manifest"
fi
# Never interrupt somebody's restore without being told to. With two-step
# verification the service only answers with a question. Then read the jobs that
# it saved.
running(){
 local reply
 reply=$(printf '{"Action":"queue"}' | "$bin/thebackup" ctl 2>&1 || true)
 if [[ $reply = *'"State":"Running"'* ]];then return 0;fi
 [[ $reply = *'"Security"'* && -n $(grep -ls '"State":"Running"' /var/lib/thebackup/*/{state.json,account-recovery-*}) ]]
}
if [[ -z $again && ${1:-} != --now ]];then
 pid=$(systemctl show -p MainPID thebackup.service)
 pid=${pid#MainPID=}
 if [[ ${pid:-0} != 0 ]] && { running || pgrep -P "$pid" >/dev/null; };then
  stop 'A backup or restore is running. Try again when it is done, or add --now to interrupt it.'
 fi
fi
# The note is there completely or not at all. An empty one would look like an
# installation that did not finish.
if ! { echo remove >"$marker.new" && sync "$marker.new" && mv -f -- "$marker.new" "$marker" && sync "$bin"; };then
 rm -f -- "$marker.new"
 stop 'The removal did not start. Check the free space of the disk.'
fi
if [[ -f $unit ]];then systemctl disable --now thebackup.service;fi
# The icon follows one setting per account. Take back only what TheBackup set.
for user in /var/cpanel/users/*;do
 if [[ -f $user ]] && grep -qx 'FEATURE-THEBACKUP=1' "$user";then
  "$cpanel/bin/whmapi1" --output=json remove_override_features_for_user "user=${user##*/}" 'features=["thebackup"]' | grep -Eq '"result": ?1' ||
   printf 'Could not remove the icon setting of %s. It has no effect without the plugin.\n' "${user##*/}" >&2
 fi
done
if [[ -f $bin/plugin.tar.gz ]];then "$cpanel/scripts/uninstall_plugin" "$bin/plugin.tar.gz" --theme=jupiter;fi
if [[ -f $app ]];then "$cpanel/bin/unregister_appconfig" "$app";fi
for path in "$whm/cgi/addon_thebackup.cgi" "$whm/addon_plugins/thebackup.png" "$ui/index.live.pl" "$unit" "$bin"/{plugin.tar.gz,thebackup,restic,thebackup.conf,uninstall.sh};do rm -f -- "$path" "$path.new";done
rm -rf -- "$bin/previous" "$bin/previous.new"
if [[ -d $ui ]];then rmdir -- "$ui";fi
systemctl daemon-reload
rm -f -- "$manifest" "$manifest.new" "$marker.new" "$marker"
rmdir -- "$bin"
echo 'Repositories, configuration, keys and recovery data have been retained.'
