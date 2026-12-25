#!/bin/bash
# Install TheBackup, or update an installed one. Run it as root from the
# unpacked package. An update keeps the previous version and brings it back if
# the new one does not start.
set -euo pipefail
cd "$(dirname "$0")"
cpanel=/usr/local/cpanel
bin=/usr/local/thebackup
whm=$cpanel/whostmgr/docroot
ui=$cpanel/base/frontend/jupiter/thebackup
unit=/etc/systemd/system/thebackup.service
stop(){ printf '%s\n' "$@" >&2;exit 1; }
[[ $EUID = 0 ]] || stop 'Run this as root.'
[[ $(uname -m) = x86_64 ]] || stop 'TheBackup needs a 64-bit Intel or AMD server.'
[[ -x $cpanel/bin/register_appconfig && -x $cpanel/scripts/install_plugin && -d $cpanel/base/frontend/jupiter ]] || stop 'cPanel with the Jupiter theme was not found on this server.'
sha256sum --check --strict --quiet SHA256SUMS || stop 'The package is damaged. Download it again.'
new=$(./thebackup version)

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
place(){
 local mode name path
 for entry in "${files[@]}";do
  read -r mode name path <<<"$entry"
  install -m "$mode" -o root -g root "$1/$name" "$path.new"
  mv -f -- "$path.new" "$path"
 done
}
register(){
 "$cpanel/bin/register_appconfig" "$bin/thebackup.conf"
 "$cpanel/scripts/install_plugin" "$bin/plugin.tar.gz" --theme=jupiter
 # The uninstaller compares the files with this list before it removes them.
 (
  umask 077
  for entry in "${files[@]}";do sha256sum "${entry##* }";done >"$bin/installed.sha256"
  sha256sum /var/cpanel/apps/thebackup.conf >>"$bin/installed.sha256"
 )
}
answers(){
 local reply
 for _ in $(seq 75);do
  if systemctl is-active --quiet thebackup.service && [[ -S /run/thebackup/panel.sock ]];then
   # With two-step verification the service answers with a question.
   reply=$("$bin/thebackup" ctl <<<'{"Action":"list"}' 2>&1 || true)
   if [[ $reply = *'"Accounts"'* || $reply = *'"Security"'* ]];then return 0;fi
  fi
  sleep .2
 done
 return 1
}

old=
if [[ -f $bin/thebackup && ! -L $bin/thebackup && ! -L $bin ]];then old=$("$bin/thebackup" version 2>/dev/null || true);fi
if [[ $old =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]];then
 if [[ $(printf '%s\n%s\n' "$old" "$new" | sort -V | tail -n 1) != "$new" ]];then stop "Version $old is installed and newer than this package ($new). Nothing was changed.";fi
 for entry in "${files[@]}";do
  if [[ -L ${entry##* } ]];then stop "Update stopped. Check this link: ${entry##* }";fi
 done
 pid=$(systemctl show -p MainPID --value thebackup.service)
 if [[ ${1:-} != --now && ${pid:-0} != 0 ]];then
  # Between two steps a backup has no helper process, so ask the service first.
  reply=$("$bin/thebackup" ctl <<<'{"Action":"queue"}' 2>&1 || true)
  if [[ $reply = *'"State":"Running"'* ]] || pgrep -P "$pid" >/dev/null;then
   stop 'A backup or restore is running. Try again when it is done, or add --now to interrupt it.'
  fi
 fi
 keep=$bin/previous
 rm -rf -- "$keep"
 mkdir -m 0700 "$keep"
 for entry in "${files[@]}";do
  read -r _ name path <<<"$entry"
  if [[ -f $path ]];then cp -p -- "$path" "$keep/$name";fi
 done
 back(){
  trap - ERR
  set +e
  echo "Version $new did not start. Bringing version $old back." >&2
  journalctl -u thebackup.service -n 10 --no-pager >&2
  kept=()
  for entry in "${files[@]}";do
   read -r _ name _ <<<"$entry"
   if [[ -f $keep/$name ]];then kept+=("$entry");fi
  done
  files=("${kept[@]}")
  place "$keep"
  register >/dev/null
  systemctl daemon-reload
  systemctl restart thebackup.service
  if answers;then stop "Version $old is running again.";fi
  stop "Version $old did not start either. Its files are in $keep."
 }
 trap back ERR
 place .
 register
 systemctl daemon-reload
 systemctl restart thebackup.service
 answers
 trap - ERR
 if [[ $old = "$new" ]];then echo "Version $new is installed again.";else echo "Updated from version $old to $new.";fi
 exit 0
fi

# Check every destination before creating anything. A dangling symlink is
# occupied, even when the file it points to is missing.
for path in "$bin" "$ui" "$whm/cgi/addon_thebackup.cgi" "$whm/addon_plugins/thebackup.png" \
 /var/cpanel/apps/thebackup.conf /{etc,run,usr/lib,usr/local/lib}/systemd/system/thebackup.service{,.d};do
 if [[ -e $path || -L $path ]];then stop "Installation stopped. Path already in use: $path";fi
done
# Only a previous installation's private directories can be reused.
for path in /etc/thebackup /var/lib/thebackup;do
 if [[ -L $path || -e $path && ( ! -d $path || $(stat -c '%u:%a' "$path") != 0:700 ) ]];then
  stop "Installation stopped. Check ownership and permissions on $path"
 fi
done
install -d -m 0755 "$bin" "$ui"
install -d -m 0700 /etc/thebackup /var/lib/thebackup
place .
register
systemctl daemon-reload
systemctl enable --now thebackup.service
if ! answers;then
 journalctl -u thebackup.service -n 10 --no-pager >&2 || true
 stop 'TheBackup is installed, but the service does not answer. See the messages above.'
fi
echo "Version $new is installed. Open WHM and search for TheBackup. No account has backups until you choose it."
