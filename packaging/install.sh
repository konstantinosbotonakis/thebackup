#!/bin/bash
# Install TheBackup, or update an installed one. Run it as root from the
# unpacked package. An update keeps the previous version and brings it back if
# the new one does not start. Run it again after an interruption.
set -euo pipefail
umask 022
cd "$(dirname "$0")"
cpanel=/usr/local/cpanel
bin=/usr/local/thebackup
whm=$cpanel/whostmgr/docroot
ui=$cpanel/base/frontend/jupiter/thebackup
unit=/etc/systemd/system/thebackup.service
app=/var/cpanel/apps/thebackup.conf
manifest=$bin/installed.sha256
# Says what was interrupted: install, update or remove.
marker=$bin/unfinished
keep=$bin/previous
stop(){ printf '%s\n' "$@" >&2;exit 1; }
[[ $EUID = 0 ]] || stop 'Run this as root.'
[[ $(uname -m) = x86_64 ]] || stop 'TheBackup needs a 64-bit Intel or AMD server.'
[[ -x $cpanel/bin/register_appconfig && -x $cpanel/scripts/install_plugin && -d $cpanel/base/frontend/jupiter ]] || stop 'cPanel with the Jupiter theme was not found on this server.'
exec 9>/run/thebackup-install.lock
flock -n 9 || stop 'TheBackup is being installed or removed right now. Try again when that is done.'
sha256sum --check --strict --quiet SHA256SUMS || stop 'The package is damaged. Download it again.'
# Read from a file, because /tmp often does not allow programs to run.
new=$(<version)

# Every installed file: mode, name in the package, place on the server. Nobody
# else may read the program. Linux then also keeps other processes of the same
# user out of its memory, where a verified session is for a moment.
files=(
 "0711 thebackup $bin/thebackup"
 "0700 restic $bin/restic"
 "0644 thebackup.conf $bin/thebackup.conf"
 "0644 plugin.tar.gz $bin/plugin.tar.gz"
 "0700 uninstall.sh $bin/uninstall.sh"
 "0755 panel.pl $whm/cgi/addon_thebackup.cgi"
 "0755 panel.pl $ui/index.live.pl"
 "0644 thebackup.png $whm/addon_plugins/thebackup.png"
 "0644 thebackup.service $unit"
)
discard(){ local entry;for entry in "${files[@]}";do rm -f -- "${entry##* }.new";done;rm -f -- "$marker.new";rm -rf -- "$keep.new"; }
# Copy each file beside its place first. A full disk stops here, while the
# installed files are still untouched.
stage(){
 local entry
 for entry in "${files[@]}";do
  # shellcheck disable=SC2086
  set -- $entry
  install -m "$1" -o root -g root "$2" "$3.new" && sync "$3.new" || return 1
 done
}
register(){
 local entry
 "$cpanel/bin/register_appconfig" "$bin/thebackup.conf"
 "$cpanel/scripts/install_plugin" "$bin/plugin.tar.gz" --theme=jupiter
 # The uninstaller compares the files with this list before it removes them.
 (
  umask 077
  for entry in "${files[@]}";do sha256sum "${entry##* }";done >"$manifest.new"
  sha256sum "$app" >>"$manifest.new"
 )
 mv -f -- "$manifest.new" "$manifest"
}
# Reading many accounts takes a while, so wait as long as the service runs and
# give up soon when it does not.
answers(){
 local reply dead=0
 for _ in $(seq 600);do
  if ! systemctl is-active --quiet thebackup.service;then
   dead=$((dead+1))
   if [[ $dead -ge 75 ]];then return 1;fi
  elif [[ -S /run/thebackup/panel.sock ]];then
   # With two-step verification the service answers with a question.
   reply=$(printf '{"Action":"list"}' | "$bin/thebackup" ctl 2>&1 || true)
   if [[ $reply = *'"Accounts"'* || $reply = *'"Security"'* ]];then return 0;fi
  fi
  sleep .2
 done
 return 1
}
# Put the staged files in place.
place(){ local entry;for entry in "${files[@]}";do mv -f -- "${entry##* }.new" "${entry##* }";done; }
start(){
 systemctl daemon-reload
 if [[ $doing = install ]];then systemctl enable thebackup.service;fi
 systemctl restart thebackup.service
 # Nothing is missing any more. Only an update can still go back.
 if [[ $doing = install ]];then finish;fi
 answers
 finish
}
switch(){ place;register;start; }
finish(){ sync "$bin" "$ui" "$whm/cgi" "$whm/addon_plugins" "${unit%/*}";rm -f -- "$marker" "$marker.new"; }
# A shell stops at the first error only outside of conditions, so the caller
# reads the result from "failed". A lost connection must not stop it halfway.
attempt(){
 trap '' HUP INT TERM PIPE
 set +e
 ( set -e;"$@" ) 9>&-
 failed=$?
 set -e
}

# Between two steps a backup has no helper process, so ask the service first.
# With two-step verification it only answers with a question. Then read the jobs
# that it saved.
running(){
 local reply
 reply=$(printf '{"Action":"queue"}' | "$bin/thebackup" ctl 2>&1 || true)
 if [[ $reply = *'"State":"Running"'* ]];then return 0;fi
 [[ $reply = *'"Security"'* && -n $(grep -ls '"State":"Running"' /var/lib/thebackup/*/{state.json,account-recovery-*}) ]]
}

# What is here already? An installation has a list of its files. Without one,
# or after a removal that did not finish, continue as for a new server.
doing=
if [[ -d $bin && ! -L $bin ]];then
 if [[ -f $marker && ! -L $marker ]];then doing=$(<"$marker")
 elif [[ -f $manifest && ! -L $manifest ]];then doing=update
 elif "$bin/thebackup" version >/dev/null 2>&1;then doing=install;fi
 if [[ -f $marker && $doing != update ]];then doing=install;fi
 pid=$(systemctl show -p MainPID thebackup.service)
 pid=${pid#MainPID=}
 if [[ ${1:-} != --now && ${pid:-0} != 0 ]];then
  if running || pgrep -P "$pid" >/dev/null;then
   stop 'A backup or restore is running. Try again when it is done, or add --now to interrupt it.'
  fi
 fi
fi

if [[ $doing = update ]];then
 for entry in "${files[@]}";do
  if [[ -L ${entry##* } ]];then stop "Update stopped. Check this link: ${entry##* }";fi
 done
 # After an interruption the installed files may be mixed. The complete
 # previous version is the one that was set aside before.
 from=$bin
 if [[ -f $marker ]];then from=$keep;fi
 old=$("$from/thebackup" version 2>/dev/null || true)
 if [[ ! $old =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]];then old=;fi
 if [[ -n $old && $(printf '%s\n%s\n' "$old" "$new" | sort -V | tail -n 1) != "$new" ]];then stop "Version $old is installed and newer than this package ($new). Nothing was changed.";fi
 trap discard EXIT
 # Links take no space. Files are only ever replaced, never changed in place.
 aside(){ ln -f -- "$1" "$2" 2>/dev/null || cp -p -- "$1" "$2"; }
 if [[ $from = "$bin" && -n $old ]];then
  rm -rf -- "$keep.new"
  mkdir -m 0700 "$keep.new"
  for entry in "${files[@]}";do
   # shellcheck disable=SC2086
   set -- $entry
   if [[ -f $3 ]];then aside "$3" "$keep.new/$2";fi
  done
  rm -rf -- "$keep"
  mv -- "$keep.new" "$keep"
 fi
 stage || stop 'The new files could not be copied. Nothing was changed.'
 # A lost connection right after this note would leave it behind.
 trap '' HUP INT TERM PIPE
 # The note is there completely or not at all. An empty one, after a power cut
 # or on a full disk, would look like a first installation without a way back.
 { echo update >"$marker.new" && sync "$marker.new" && mv -f -- "$marker.new" "$marker" && sync "$bin"; } || stop 'The new files could not be copied. Nothing was changed.'
 attempt switch
 if [[ $failed = 0 ]];then
  trap - EXIT
  if [[ $old = "$new" || -z $old ]];then echo "Version $new is installed again.";else echo "Updated from version $old to $new.";fi
  if ! systemctl is-enabled --quiet thebackup.service;then echo 'TheBackup does not start with the server. To change that, run: systemctl enable thebackup';fi
  exit 0
 fi
 journalctl -u thebackup.service -n 10 --no-pager >&2 || true
 if [[ -z $old ]];then stop "Version $new is installed, but it does not start. See the messages above.";fi
 echo "Version $new did not start. Bringing version $old back." >&2
 back(){
  local entry kept=()
  for entry in "${files[@]}";do
   # shellcheck disable=SC2086
   set -- $entry
   if [[ -f $keep/$2 ]];then aside "$keep/$2" "$3.new";kept+=("$entry");else rm -f -- "$3";fi
  done
  files=("${kept[@]}")
  place
  # The old service matters more than its pages.
  register || true
  start
 }
 attempt back >/dev/null
 if [[ $failed = 0 ]];then stop "Version $old is running again.";fi
 stop "Version $old did not start either. Its files are in $keep."
fi

# Check every destination before creating anything. A dangling symlink is
# occupied, even when the file it points to is missing.
unused(){ [[ ! -e $1 && ! -L $1 ]] || [[ -d $1 && ! -L $1 && -z $(ls -A "$1") ]]; }
for path in "$bin" "$ui" "$whm/cgi/addon_thebackup.cgi" "$whm/addon_plugins/thebackup.png" "$app" "$unit";do
 if ! unused "$path" && [[ -z $doing || -L $path ]];then stop "Installation stopped. Path already in use: $path";fi
done
for path in "$unit.d" /{run,usr/lib,usr/local/lib}/systemd/system/thebackup.service{,.d};do
 if ! unused "$path";then stop "Installation stopped. Path already in use: $path";fi
done
# Only a previous installation's private directories can be reused.
for path in /etc/thebackup /var/lib/thebackup;do
 if [[ -L $path || -e $path && ( ! -d $path || $(stat -c '%u:%a' "$path") != 0:700 ) ]];then
  stop "Installation stopped. Check ownership and permissions on $path"
 fi
done
doing=install
install -d -m 0755 "$bin"
echo install >"$marker"
install -d -m 0755 "$ui"
install -d -m 0700 /etc/thebackup /var/lib/thebackup
stage || stop 'The files could not be copied. Run this again after the problem is solved.'
attempt switch
if [[ $failed != 0 ]];then
 journalctl -u thebackup.service -n 10 --no-pager >&2 || true
 if [[ -f $marker ]];then stop 'The installation did not finish. See the messages above, then run this again.';fi
 stop 'TheBackup is installed, but the service does not answer. See the messages above.'
fi
echo "Version $new is installed. Open WHM and search for TheBackup. No account has backups until you choose it."
