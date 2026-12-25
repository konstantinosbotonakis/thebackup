#!/bin/bash
# These commands validate the package contract with test doubles. They
# cannot validate a real cPanel installation or systemd.
set -euo pipefail
test -f /.dockerenv
test ! -e /usr/local/cpanel
cpanel=/usr/local/cpanel
mkdir -p "$cpanel"/{scripts,bin,base/frontend/jupiter,whostmgr/{addonfeatures,docroot/{cgi,addon_plugins}}} /etc/systemd/system /var/cpanel/apps
# Runs the installed program the way systemd would.
cat >/usr/local/bin/systemctl <<'SH'
#!/bin/bash
set -eu
pid=$(cat /run/tb.pid 2>/dev/null || true)
alive(){ [[ -n $pid && -d /proc/$pid ]] && ! grep -q '^State:.Z' "/proc/$pid/status"; }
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
 'show -p MainPID --value thebackup.service') if alive;then echo "$pid";else echo 0;fi;exit;;
 'enable --now thebackup.service') begin;;
 'restart thebackup.service') end;begin;;
 'disable --now thebackup.service') end;;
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
tar -xOf "$1" install.json | perl -MJSON::PP -0777 -ne 'my $l=decode_json($_)->[0];exit 1 unless $l->{uri} eq "thebackup/index.live.pl" && $l->{if} eq "\$CPDATA{\x27FEATURE-THEBACKUP\x27}"'
tar -xOf "$1" thebackup.svg | grep -q '<svg'
# The feature manager learns the name from the plugin.
echo 'thebackup:TheBackup' >/usr/local/cpanel/whostmgr/addonfeatures/thebackup
SH
cp "$cpanel/scripts/"{install_plugin,uninstall_plugin}
chmod +x /usr/local/bin/systemctl "$cpanel"/{bin,scripts}/*
# Simulate a second panel plugin. No proprietary software is installed.
ui=$cpanel/base/frontend/jupiter
whm=$cpanel/whostmgr/docroot
mkdir -p "$ui/otherbackup" /var/cpanel/users /srv/lab
adjacent=("$ui/otherbackup" "$whm/cgi/addon_otherbackup.cgi" "$whm/addon_plugins/otherbackup.png" /var/cpanel/apps/otherbackup.conf /etc/systemd/system/otherbackup.service /srv/lab/repository)
for entry in "$ui/otherbackup/index.live.pl" "${adjacent[@]:1:4}";do printf 'existing %s\n' "$entry" >"$entry";done
# This repository has separate credentials and one pre-existing snapshot.
(umask 077;head -c 36 /dev/urandom|base64 >/srv/lab/other.key)
other(){ /restic --no-cache -r /srv/lab/repository -p /srv/lab/other.key "$@"; }
printf 'Original content\n' >/srv/lab/example
other init >/dev/null
other backup /srv/lab/example >/dev/null
inventory(){
 find "${adjacent[@]}" -print0 |sort -z|xargs -0 stat -c '%n %i %a %u %g %y'
 find "${adjacent[@]}" -type f -print0 |sort -z|xargs -0 sha256sum
}
inventory >/tmp/baseline
intact(){
 inventory >/tmp/current
 cmp /tmp/baseline /tmp/current
 other --no-lock dump latest /srv/lab/example |cmp /srv/lab/example -
}
cd /tmp
tar -xzf /bundle
# Attributes of the build computer make tar print a warning for every file.
if gzip -dc /bundle | grep -aq 'xattr\.com\.';then exit 1;fi
cd thebackup-0.1.0
test "$(stat -c %U:%G install.sh thebackup restic | sort -u)" = root:root
test -s LICENSES-restic.txt
cp thebackup.png /tmp/original.png
printf damaged >thebackup.png
if ./install.sh;then echo 'accepted a damaged package';exit 1;fi
cp /tmp/original.png thebackup.png
test ! -e /usr/local/thebackup
icon=$whm/addon_plugins/thebackup.png
printf occupied >"$icon"
if ./install.sh;then echo 'overwrote a pre-existing icon';exit 1;fi
test "$(cat "$icon")" = occupied
rm "$icon"
for path in /usr/local/thebackup "$ui/thebackup" "$icon" /etc/thebackup /var/lib/thebackup /etc/systemd/system/thebackup.service;do
 ln -s /srv/lab/nonexistent "$path"
 if ./install.sh;then echo 'accepted an occupied path';exit 1;fi
 test -L "$path" && test ! -e /srv/lab/nonexistent
 unlink "$path"
done
mkdir -m 755 /etc/thebackup
if ./install.sh;then echo 'accepted non-private configuration';exit 1;fi
test "$(stat -c '%a' /etc/thebackup)" = 755
rmdir /etc/thebackup
test ! -e /tmp/service-log
intact
./install.sh
test -s exim-incoming.conf
cmp exim-incoming.conf /packaging/exim-incoming.conf
test ! -e /var/lib/thebackup-incoming
test -x "$cpanel/base/frontend/jupiter/thebackup/index.live.pl"
# A program that its user cannot read cannot be read in memory either.
test "$(stat -c '%a' /usr/local/thebackup/thebackup)" = 711
test -x "$cpanel/whostmgr/docroot/cgi/addon_thebackup.cgi"
test "$(/usr/local/thebackup/thebackup version)" = 0.1.0
grep -q 'enable --now' /tmp/service-log
cmp restic /restic
main(){ systemctl show -p MainPID --value thebackup.service; }
installed(){ sha256sum --check --strict --status /usr/local/thebackup/installed.sha256; }
installed
# The same version again, as after a damaged file.
first=$(main)
printf broken >"$icon"
./install.sh | grep -q 'installed again'
cmp thebackup.png "$icon"
installed
test "$(main)" != "$first"
echo 'PASS: the same package repairs an installation'
# A newer version that does not start. The old one must run again at once.
other_version(){
 rm -rf "/tmp/$1";cp -a /tmp/thebackup-0.1.0 "/tmp/$1"
 printf '#!/bin/sh\nif test "$1" = version;then echo %s;exit;fi\n%s\n' "$2" "$3" >"/tmp/$1/thebackup"
 (cd "/tmp/$1" && echo '# changed' >>thebackup.service && find . -type f ! -name SHA256SUMS | sort | xargs sha256sum >SHA256SUMS)
}
other_version bad 0.1.1 'echo "cannot start";exit 1'
before=$(sha256sum /usr/local/thebackup/{thebackup,restic} /etc/systemd/system/thebackup.service)
if /tmp/bad/install.sh >/tmp/update.log 2>&1;then exit 1;fi
grep -q 'Version 0.1.0 is running again' /tmp/update.log
grep -q 'cannot start' /tmp/update.log
test "$(sha256sum /usr/local/thebackup/{thebackup,restic} /etc/systemd/system/thebackup.service)" = "$before"
installed
/usr/local/thebackup/thebackup ctl <<<'{"Action":"list"}' >/dev/null
echo 'PASS: a version that does not start is replaced by the previous one'
other_version older 0.0.9 'exec /tmp/thebackup-0.1.0/thebackup "$@"'
if /tmp/older/install.sh >/tmp/update.log 2>&1;then exit 1;fi
grep -q 'newer than this package' /tmp/update.log
test "$(sha256sum /usr/local/thebackup/{thebackup,restic} /etc/systemd/system/thebackup.service)" = "$before"
other_version good 0.2.0 'exec /tmp/thebackup-0.1.0/thebackup "$@"'
/tmp/good/install.sh | grep -q 'Updated from version 0.1.0 to 0.2.0'
test "$(/usr/local/thebackup/thebackup version)" = 0.2.0
installed
test "$(stat -c %a /usr/local/thebackup/previous)" = 700
cmp /tmp/thebackup-0.1.0/thebackup /usr/local/thebackup/previous/thebackup
echo 'PASS: an update keeps the previous version'
# Go back to the real program for the rest of this test.
rm -rf /usr/local/thebackup/thebackup
install -m 0711 thebackup /usr/local/thebackup/thebackup
./install.sh >/dev/null
installed
if su -s /bin/sh nobody -c './install.sh' >/dev/null 2>&1;then exit 1;fi
before=$(wc -l </tmp/service-log)
mv "$icon" /tmp/original-icon
printf 'replacement icon' >"$icon"
if ./uninstall.sh; then echo 'removed a replaced file';exit 1;fi
test "$(cat "$icon")" = 'replacement icon'
test "$(wc -l </tmp/service-log)" = "$before"
test -x /usr/local/thebackup/thebackup
rm "$icon"
ln -s /tmp/original-icon "$icon"
if ./uninstall.sh; then echo 'removed a substituted link';exit 1;fi
test -L "$icon"
test "$(wc -l </tmp/service-log)" = "$before"
unlink "$icon"
mv /tmp/original-icon "$icon"
intact
# Run the actual installed daemon and storage binary against one synthetic
# account while the other plugin and repository stay in place.
for name in tbdemo bystander;do
 adduser -D "$name"
 printf 'STARTDATE=100\nOWNER=root\nDNS=%s.test\n' "$name" >"/var/cpanel/users/$name"
done
printf 'test account content\n' >/home/tbdemo/example
chown tbdemo:tbdemo /home/tbdemo/example
cat >"$cpanel/scripts/pkgacct" <<'SH'
#!/bin/bash
set -eu
test "${@: -2:1}" = tbdemo
dest="${!#}/cpmove-tbdemo/homedir"
mkdir -p "$dest"
cp /home/tbdemo/example "$dest/example"
while test -e /tmp/hold;do sleep .1;done
SH
chmod 755 "$cpanel/scripts/pkgacct"
export PATH=/usr/local/thebackup:$PATH
thebackup enrol tbdemo /srv/test-repo
systemctl restart thebackup.service
trap 'systemctl disable --now thebackup.service' EXIT
for n in $(seq 100);do if thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then break;fi;sleep .1;done
thebackup ctl <<<'{"Action":"list"}' | perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Accounts};die unless @$d==1 && $d->[0]{Name} eq "tbdemo"'
if su -s /bin/sh bystander -c '/usr/local/thebackup/thebackup ctl' <<<'{"Action":"list"}' >/dev/null 2>&1;then exit 1;fi
thebackup ctl <<<'{"Action":"backup","Account":"tbdemo"}' >/dev/null
for n in $(seq 250);do
 point=$(thebackup ctl <<<'{"Action":"status","Account":"tbdemo"}'|perl -MJSON::PP -0777 -ne '
 my $s=decode_json($_)->{State};die if $s->{Jobs}[0]{State} eq "Failed";print $s->{Points}[0]{ID}//""')
 if [[ -n $point ]];then break;fi
 sleep .2
done
test -n "$point"
# Never interrupt somebody's restore without being told to.
touch /tmp/hold
thebackup ctl <<<'{"Action":"backup","Account":"tbdemo"}' >/dev/null
last(){ thebackup ctl <<<'{"Action":"status","Account":"tbdemo"}'|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}'; }
until_job(){ for n in $(seq 250);do if [[ $(last) = "$1" ]];then return;fi;sleep .2;done;echo "The job is $(last), not $1";exit 1; }
until_job Running
first=$(main)
# The second try cannot see any helper process, like between two steps.
mkdir /tmp/blind;printf '#!/bin/sh\nexit 1\n' >/tmp/blind/pgrep;chmod 755 /tmp/blind/pgrep
for path in "$PATH" "/tmp/blind:$PATH";do
 if PATH=$path ./install.sh >/tmp/update.log 2>&1;then exit 1;fi
 grep -q 'A backup or restore is running' /tmp/update.log
 test "$(main)" = "$first"
done
rm /tmp/hold
until_job Completed
./install.sh | grep -q 'installed again'
thebackup ctl <<<'{"Action":"status","Account":"tbdemo"}'|perl -MJSON::PP -0777 -ne '
 my $s=decode_json($_)->{State};die unless @{$s->{Points}}==2 && $s->{Jobs}[0]{State} eq "Completed"'
echo 'PASS: an update waits for running work and keeps accounts and backups'
folder=$(thebackup recover tbdemo "$point")
cmp /home/tbdemo/example "$folder/homedir/example"
test ! -e /etc/thebackup/bystander.json
intact
trap - EXIT
# Only the account with backups got the icon. The others were never touched.
test "$(cat /tmp/icon-log)" = 'add_override_features_for_user user=tbdemo'
grep -qx FEATURE-THEBACKUP=1 /var/cpanel/users/tbdemo
! grep -q THEBACKUP /var/cpanel/users/bystander
touch /etc/thebackup/keep /var/lib/thebackup/keep
/usr/local/thebackup/uninstall.sh
test ! -e /usr/local/thebackup
test -f /etc/thebackup/keep && test -f /var/lib/thebackup/keep
test ! -e /var/cpanel/apps/thebackup.conf
test ! -e "$cpanel/whostmgr/docroot/cgi/addon_thebackup.cgi"
test ! -e "$cpanel/base/frontend/jupiter/thebackup/index.live.pl"
! grep -q THEBACKUP /var/cpanel/users/tbdemo
intact
test -s /etc/thebackup/tbdemo.json && test -s /srv/test-repo/config
echo 'PASS: independent plugin and encrypted repository unchanged through install, backup, recovery and uninstall'
echo 'PASS: installer contract, checksum, uninstall, data preservation'
