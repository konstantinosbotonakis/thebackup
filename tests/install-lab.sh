# Test doubles for systemd and the cPanel programs that the installer calls.
cpanel=/usr/local/cpanel
mkdir -p "$cpanel"/{scripts,bin,base/frontend/jupiter,whostmgr/{addonfeatures,docroot/{cgi,addon_plugins}}} /etc/systemd/system /var/cpanel/{apps,users}
# Runs the installed program the way systemd would.
cat >/usr/local/bin/systemctl <<'SH'
#!/bin/bash
set -eu
pid=$(cat /run/tb.pid 2>/dev/null || true)
alive(){ [[ -n $pid && -d /proc/$pid ]] && ! grep -qs '^State:.Z' "/proc/$pid/status"; }
end(){ if alive;then kill "$pid";while alive;do sleep .1;done;fi;rm -rf /run/thebackup /run/tb.pid; }
begin(){
 grep -qx 'ExecStart=/usr/local/thebackup/thebackup serve' /etc/systemd/system/thebackup.service
 mkdir -p /run/thebackup
 setsid /usr/local/thebackup/thebackup serve >>/tmp/service.out 2>&1 &
 echo $! >/run/tb.pid
}
case "$*" in
 daemon-reload) ;;
 'is-active --quiet thebackup.service') alive;exit;;
 'show -p MainPID thebackup.service') if alive;then echo "MainPID=$pid";else echo MainPID=0;fi;exit;;
 'is-enabled --quiet thebackup.service') [[ -e /tmp/enabled ]];exit;;
 'enable thebackup.service') touch /tmp/enabled;;
 'restart thebackup.service') end;begin;;
 'disable --now thebackup.service') rm -f /tmp/enabled;end;;
 *) echo "Unexpected service operation" >&2;exit 1;;
esac
echo "$*" >>/tmp/service-log
SH
printf '#!/bin/sh\ntail -n 5 /tmp/service.out\n' >/usr/local/bin/journalctl
chmod 755 /usr/local/bin/journalctl
cat >"$cpanel/bin/register_appconfig" <<'SH'
#!/bin/sh
set -eu
grep -qx 'user=$authuser' "$1"
# WHM adds /cgi/ to entryurl, so a prefix here gives the menu a dead link.
grep -qx 'entryurl=addon_thebackup.cgi' "$1"
cp "$1" /var/cpanel/apps/thebackup.conf
SH
cat >"$cpanel/bin/unregister_appconfig" <<'SH'
#!/bin/sh
set -eu
test "$1" = /var/cpanel/apps/thebackup.conf
rm "$1"
SH
# cPanel keeps feature overrides in the account's own file.
cat >"$cpanel/bin/whmapi1" <<'SH'
#!/bin/sh
set -eu
file=/var/cpanel/users/${3#user=}
test "$1" = --output=json && test -f "$file"
sed -i '/^FEATURE-THEBACKUP=/d' "$file"
case "$2 $4" in
 'add_override_features_for_user features={"thebackup":"1"}') echo FEATURE-THEBACKUP=1 >>"$file";;
 'remove_override_features_for_user features=["thebackup"]') ;;
 *) exit 1;;
esac
echo "$2 $3" >>/tmp/icon-log
echo '{"metadata":{"result":1,"reason":"OK"}}'
SH
cat >"$cpanel/scripts/install_plugin" <<'SH'
#!/bin/sh
set -eu
test "$2" = --theme=jupiter
# The icon has to stay readable for the pages of every account.
test "$(umask)" = 0022
if test -e /tmp/fail-plugin;then echo 'plugin failed' >&2;exit 1;fi
while test -e /tmp/slow;do sleep .1;done
tar -xOf "$1" install.json | perl -MJSON::PP -0777 -ne 'my $l=decode_json($_)->[0];exit 1 unless $l->{uri} eq "thebackup/index.live.pl" && $l->{if} eq "\$CPDATA{\x27FEATURE-THEBACKUP\x27}"'
tar -xOf "$1" thebackup.svg | grep -q '<svg'
# The feature manager learns the name from the plugin.
echo 'thebackup:TheBackup' >/usr/local/cpanel/whostmgr/addonfeatures/thebackup
SH
cp "$cpanel/scripts/"{install_plugin,uninstall_plugin}
chmod +x /usr/local/bin/systemctl "$cpanel"/{bin,scripts}/*
