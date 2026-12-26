#!/bin/bash
# Interrupt the installer and the uninstaller at every step. A small stand-in
# replaces the program and keeps it short. With a number, only every so many
# steps are tried.
set -Eeuo pipefail
test -f /.dockerenv
test ! -e /usr/local/cpanel
source /tests/install-lab.sh
every=${1:-1}
trap 'echo "failed at line $LINENO: $BASH_COMMAND";tail -n 20 /tmp/out' ERR
bin=/usr/local/thebackup
ui=$cpanel/base/frontend/jupiter/thebackup
whm=$cpanel/whostmgr/docroot
unit=/etc/systemd/system/thebackup.service
mkdir /tmp/shim /tmp/work
printf 'DNS=alice.example.test\nFEATURE-THEBACKUP=1\n' >/var/cpanel/users/alice
tar -xzf /bundle -C /tmp/work
mv /tmp/work/thebackup-* /tmp/real
# package VERSION [CONTENT OF SERVE] makes a complete package.
# The installer ignores signals for a while. Only systemd would hide that from a service.
socket='exec perl -MIO::Socket::UNIX -e '"'"'$SIG{TERM}="DEFAULT";IO::Socket::UNIX->new(Local=>"/run/thebackup/panel.sock",Listen=>1) or die;sleep 9999 while 1'"'"
package(){
 rm -rf /tmp/pkg;mkdir /tmp/pkg
 cp /tmp/real/{install.sh,uninstall.sh,thebackup.conf,plugin.tar.gz,panel.pl,thebackup.png,thebackup.service} /tmp/pkg/
 echo "# $1" >>/tmp/pkg/thebackup.service
 { echo "$1";head -c 3000000 /dev/zero; } >/tmp/pkg/restic
 echo "$1" >/tmp/pkg/version
 cat >/tmp/pkg/thebackup <<SH
#!/bin/sh
case \$1 in
 version) echo $1;;
 ctl) cat >/dev/null;if test -S /run/thebackup/panel.sock;then echo '{"Accounts":[]}';fi;;
 serve) ${2:-$socket};;
esac
SH
 chmod 755 /tmp/pkg/thebackup
 (cd /tmp/pkg && sha256sum ./* >/tmp/sums && mv /tmp/sums SHA256SUMS)
}
# Count the commands of the script and end it before a certain one.
for name in install mv ln cp rm mkdir sync sha256sum rmdir systemctl flock;do
 cat >"/tmp/shim/$name" <<SH
#!/bin/sh
read step </tmp/step;read at </tmp/at
step=\$((step+1));echo \$step >/tmp/step;echo "$name \$*" >/tmp/last
if test \$step = \$at;then read signal </tmp/signal;read group </tmp/group;kill -\$signal -- -\$group;fi
exec $(type -P "$name") "\$@"
SH
done
printf '#!/bin/sh\nexec %s .01\n' "$(type -P sleep)" >/tmp/shim/sleep
chmod 755 /tmp/shim/*
# interrupted STEP SIGNAL SCRIPT succeeds when the signal arrived.
interrupted(){
 echo 0 >/tmp/step;echo "$1" >/tmp/at;echo "$2" >/tmp/signal
 PATH=/tmp/shim:$PATH setsid bash -c 'echo $$ >/tmp/group;exec bash "$1"' - "$3" >/tmp/out 2>&1 &
 { wait $! || true; } 2>/dev/null
 [[ $(cat /tmp/step) -ge $1 ]]
}
# A power cut also takes what a program wrote, but did not sync yet.
lost(){ local file;file=$(sed -n 's/^sync //p' /tmp/last);if [[ -f $file ]];then : >"$file";echo "$file";fi; }
run(){ PATH=/tmp/shim:$PATH bash "$@" >/tmp/out 2>&1; }
echo none >/tmp/at
echo 0 >/tmp/step
alive(){ systemctl is-active --quiet thebackup.service; }
version(){ "$bin/thebackup" version; }
# complete VERSION checks everything that a finished installation has.
complete(){
 test "$(version)" = "$1"
 test "$(head -n 1 "$bin/restic" | tr -d '\0')" = "$1"
 grep -qx "# $1" "$unit"
 sha256sum --check --strict --status "$bin/installed.sha256"
 test "$(stat -c %a "$bin/installed.sha256")" = 600
 test "$(stat -c %a "$bin" "$bin/thebackup" "$bin/restic" "$ui/index.live.pl" "$whm/cgi/addon_thebackup.cgi" "$unit" | xargs)" = '755 711 700 755 755 644'
 test ! -e "$bin/unfinished"
 test -z "$(find "$bin" "$ui" "$whm" /etc/systemd/system -name '*.new')"
 test -e /tmp/enabled
 alive
}
clean(){
 systemctl disable --now thebackup.service
 rm -rf "$bin" "$ui" "$whm/cgi/addon_thebackup.cgi" "$whm/addon_plugins/thebackup.png" "$unit" /var/cpanel/apps/thebackup.conf
}
gone(){
 for path in "$bin" "$ui" "$whm/cgi/addon_thebackup.cgi" "$whm/addon_plugins/thebackup.png" "$unit" /var/cpanel/apps/thebackup.conf /tmp/enabled;do test ! -e "$path";done
 if alive;then exit 1;fi
}

package 1.0.0
for ((at=1;;at+=every));do
 if ! interrupted $at KILL /tmp/pkg/install.sh;then break;fi
 lost >/dev/null
 if ! run /tmp/pkg/install.sh;then echo "cannot continue after step $at";cat /tmp/out;exit 1;fi
 complete 1.0.0
 clean
done
complete 1.0.0
echo "PASS: a first installation continues after a stop at any of $(cat /tmp/step) steps"

for ((at=1;;at+=every));do
 old=$(version)
 package "1.0.$at"
 if ! interrupted $at KILL /tmp/pkg/install.sh;then break;fi
 # Whatever is there after a power cut can run.
 [[ $(version) = "$old" || $(version) = "1.0.$at" ]]
 cut=$(lost)
 if [[ $cut = "$bin/unfinished"* ]] || { ((at/every%3==1)) && [[ -e $bin/unfinished ]]; };then
  # The next try does not start. The complete old version has to come back.
  package "1.0.$at" 'echo "cannot start";exit 1'
  if run /tmp/pkg/install.sh;then exit 1;fi
  grep -q "Version $old is running again" /tmp/out
  complete "$old"
  package "1.0.$at"
 fi
 run /tmp/pkg/install.sh
 complete "1.0.$at"
 if grep -q "Updated from version $old " /tmp/out;then test "$("$bin/previous/thebackup" version)" = "$old";fi
done
complete "1.0.$at"
echo "PASS: an update continues or goes back after a stop at any of $(cat /tmp/step) steps"

last=$at
signals=(HUP INT TERM)
for ((at=1;;at++));do
 old=$(version)
 last=$((last+1))
 package "1.0.$last"
 if ! interrupted $at ${signals[at%3]} /tmp/pkg/install.sh;then break;fi
 complete "$(version)"
 [[ $(version) = "$old" || $(version) = "1.0.$last" ]]
done
echo 'PASS: a lost connection leaves the old or the new version, never a mixture'

old=$(version)
package 1.1.0
if (ulimit -f 1000;run /tmp/pkg/install.sh);then exit 1;fi
grep -q 'Nothing was changed' /tmp/out
complete "$old"
echo 'PASS: a full disk changes nothing'

touch /tmp/fail-plugin
if run /tmp/pkg/install.sh;then exit 1;fi
grep -q "Version $old is running again" /tmp/out
rm /tmp/fail-plugin
test "$(version)" = "$old"
alive
run /tmp/pkg/install.sh
complete 1.1.0
echo 'PASS: a step that fails brings the previous version back'

touch /tmp/slow
bash /tmp/pkg/install.sh >/tmp/first 2>&1 &
first=$!
for i in $(seq 200);do if [[ -e $bin/unfinished ]];then break;fi;sleep .05;done
for script in install.sh uninstall.sh;do
 if run "/tmp/pkg/$script";then exit 1;fi
 grep -q 'installed or removed right now' /tmp/out
done
rm /tmp/slow
wait $first
complete 1.1.0
echo 'PASS: two installations at the same time do not mix'

(umask 077;run /tmp/pkg/install.sh)
complete 1.1.0
: >"$bin/thebackup"
run /tmp/pkg/install.sh
complete 1.1.0
rm /tmp/enabled
run /tmp/pkg/install.sh
grep -q 'does not start with the server' /tmp/out
touch /tmp/enabled
# Docker mounts this folder without permission to run programs, like /tmp on
# many cPanel servers.
cp -a /tmp/pkg /dev/shm/pkg
if /dev/shm/pkg/thebackup version 2>/dev/null;then exit 1;fi
run /dev/shm/pkg/install.sh
complete 1.1.0
echo 'PASS: private umask, an emptied program and a folder that cannot run programs'

if (trap '' XFSZ;ulimit -f 0;PATH=/tmp/shim:$PATH bash /tmp/pkg/uninstall.sh 2>/dev/null);then exit 1;fi
complete 1.1.0
run /tmp/pkg/uninstall.sh
gone
run /tmp/pkg/install.sh
complete 1.1.0
echo 'PASS: a full disk stops a removal before it starts'

for ((at=1;;at+=every));do
 if ! interrupted $at KILL /tmp/pkg/uninstall.sh;then break;fi
 lost >/dev/null
 # Either finish the removal or change your mind.
 if ((at/every%2)) && [[ -e $bin ]];then (umask 077;run /tmp/pkg/uninstall.sh);gone;fi
 run /tmp/pkg/install.sh
 complete 1.1.0
done
gone
test ! -e "$bin.new"
if grep -q THEBACKUP /var/cpanel/users/alice;then exit 1;fi
echo "PASS: a removal continues after a stop at any of $(cat /tmp/step) steps"
