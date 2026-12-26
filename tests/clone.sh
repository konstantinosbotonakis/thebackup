#!/bin/bash
# Two disposable Linux filesystems sharing only a loopback network.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${TEST_THEBACKUP:?}" "${TEST_LINUX_RESTIC:?}"
target=
source_id=
cleanup(){
 if test -n "$source_id";then docker rm -f -v "$source_id" >/dev/null;fi
 if test -n "$target";then docker rm -f -v "$target" >/dev/null;fi
}
trap cleanup EXIT
host(){
 docker run --detach --platform linux/amd64 --network "$1" \
  -v "$TEST_THEBACKUP:/thebackup:ro" -v "$TEST_LINUX_RESTIC:/restic:ro" \
  -v "$PWD/tests:/tests:ro" thebackup-test:local sleep 1800
}
target=$(host none)
source_id=$(host "container:$target")
src(){ docker exec -i "$source_id" /bin/bash -euo pipefail -c "export PATH=/usr/local/thebackup:\$PATH; $1"; }
dst(){ docker exec -i "$target" /bin/bash -euo pipefail -c "export PATH=/usr/local/thebackup:\$PATH; $1"; }
src 'bash /tests/clone-lab.sh source'
dst 'bash /tests/clone-lab.sh destination'
src 'cat /root/.ssh/id_ed25519.pub' | dst 'printf "%s " "restrict,command=\"/lab/receive\"" >/root/.ssh/authorized_keys;cat >>/root/.ssh/authorized_keys'
dst 'cat /tmp/hostkey.pub' | src 'printf "127.0.0.1 " >/root/.ssh/known_hosts;cat >>/root/.ssh/known_hosts'
src 'mv /root/.ssh/known_hosts /root/.ssh/verified; if thebackup clone-add standby lab >/dev/null 2>&1;then exit 1;fi;mv /root/.ssh/verified /root/.ssh/known_hosts;thebackup clone-add standby lab'
# Browser fixture ready
dst 'touch /lab/drop'
src 'bash /tests/clone-lab.sh interrupt'
dst 'test ! -e /lab/calls;test ! -e /home/alice
cd /var/lib/thebackup/clones/alice
test ! -e cpmove-alice.tar
test "$(stat -c %s blocks)" = 2097208
test "$(stat -c %u:%a blocks)" = 0:600
test "$(stat -c %u:%a /var/lib/thebackup/clone-peers/key-alice)" = 0:600
if grep -aFq alice.example.test blocks;then exit 1;fi
rm /lab/drop'
src 'bash /tests/clone-lab.sh initial'
dst 'bash /tests/clone-lab.sh check;sed -i "s/alice.example.test: alice/alice.example.test: bob/" /etc/userdomains'
src 'bash /tests/clone-lab.sh domain'
dst 'test "$(wc -l </lab/calls)" = 1;sed -i "s/alice.example.test: bob/alice.example.test: alice/" /etc/userdomains'
echo 'PASS: a domain mapped to a different destination account blocked refresh'
photo(){ "$1" 'sha256sum /home/alice/public_html/photos.bin' | cut -d" " -f1; }
test "$(photo src)" = "$(photo dst)"
dst 'cd /var/lib/thebackup/clones/alice
test ! -e cpmove-alice.tar
if grep -aFq "SELECT 42" blocks;then exit 1;fi
dd if=/dev/zero of=blocks bs=32 seek=98304 count=1 conv=notrunc status=none'
src 'bash /tests/clone-lab.sh refresh'
test "$(photo src)" = "$(photo dst)"
dst 'test ! -e /var/lib/thebackup/clones/alice/cpmove-alice.tar'
echo 'PASS: encrypted block cache, interrupted transfer, corrupted block replaced and destination content verified'
# The source leaves while the receiver waits for another restore. The readable
# package must not stay behind.
dst 'nohup perl -MFcntl=:flock -e "open my \$f,q(>>),q(/var/lib/thebackup/restorepkg.lock) or die;flock \$f,LOCK_EX or die;sleep 600" >/dev/null 2>&1 & echo $! >/lab/holder'
src 'bash /tests/clone-lab.sh cancelled' &
leaving=$!
dst 'written(){ pid=$(pgrep -f "[t]hebackup clone-receive east"|head -n 1);test -n "$pid" && sed -n "s/^wchar: //p" "/proc/$pid/io"; }
for i in $(seq 120);do a=$(written||:);sleep 2;b=$(written||:);if [[ -n $a && ${a:-0} -gt 1000 && $a = "$b" ]];then exit;fi;done;exit 1'
src 'touch /lab/cancel'
wait "$leaving"
dst 'kill "$(cat /lab/holder)"
for i in $(seq 300);do if ! pgrep -f "[t]hebackup clone-receive east" >/dev/null;then break;fi;sleep .1;done
if pgrep -f "[t]hebackup clone-receive east";then exit 1;fi
test ! -e /var/lib/thebackup/clones/alice/cpmove-alice.tar || { echo "a readable package stayed behind";exit 1; }'
echo 'PASS: a source that leaves early leaves no readable package on the receiver'
dst 'test "$(cat /home/alice/public_html/index.html)" = updated;test "$(wc -l </lab/calls)" = 2;test "$(cat /home/bob/marker)" = neighbour;test -e /var/cpanel/suspended/alice'
src 'bash /tests/clone-lab.sh collision'
dst 'test "$(cat /home/bob/marker)" = neighbour;test "$(wc -l </lab/calls)" = 2;touch /lab/unconfirmed'
src 'bash /tests/clone-lab.sh uncertain'
dst 'test "$(wc -l </lab/calls)" = 3;test -s /var/lib/thebackup/clones/alice/cpmove-alice.tar;run=$(thebackup clone-status east alice|perl -MJSON::PP -0777 -ne "my \$r=decode_json(\$_);die unless \$r->{Pending};print \$r->{Run}");rm /lab/unconfirmed;thebackup clone-resolve east alice "$run" --confirm-verified;test ! -e /var/lib/thebackup/clones/alice/cpmove-alice.tar'
src 'bash /tests/clone-lab.sh retry'
dst 'touch /lab/old'
src 'bash /tests/clone-lab.sh older'
dst 'rm /lab/old'
dst 'test "$(wc -l </lab/calls)" = 5;sed -i "s/STARTDATE=333/STARTDATE=444/" /var/cpanel/users/alice'
src 'bash /tests/clone-lab.sh reused'
dst 'test "$(wc -l </lab/calls)" = 5;sed -i "s/STARTDATE=444/STARTDATE=333/" /var/cpanel/users/alice;thebackup clone-deny east'
src 'bash /tests/clone-lab.sh disabled'
dst 'test "$(wc -l </lab/calls)" = 5;test "$(cat /home/bob/marker)" = neighbour'
echo 'PASS: destination identity and receive permission changes blocked fresh transfers'
src 'bash /tests/clone-lab.sh unpaired'
