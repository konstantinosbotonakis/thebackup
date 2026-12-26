#!/bin/bash
set -Eeuo pipefail
test -e /.dockerenv
export PATH=/usr/local/thebackup:$PATH
if [[ $1 = source || $1 = destination ]];then
 test ! -e /usr/local/cpanel
 test ! -e /root/.ssh
 mkdir -m 700 /root/.ssh /etc/thebackup /var/lib/thebackup /lab
 mkdir -p /usr/local/cpanel/{bin,scripts} /usr/local/thebackup /run/thebackup /var/cpanel/{users,suspended}
 cp /thebackup /usr/local/thebackup/thebackup
 cp /restic /usr/local/thebackup/restic
 adduser -D bob
 echo neighbour >/home/bob/marker
 printf 'STARTDATE=111\nDNS=bob.example.test\nOWNER=root\n' >/var/cpanel/users/bob
fi
if [[ $1 = destination ]];then
 test ! -e /etc/userdomains
 echo "bob.example.test: bob" >/etc/userdomains
 ssh-keygen -q -t ed25519 -N '' -f /tmp/hostkey
 cat >/usr/local/cpanel/scripts/restorepkg <<'SCRIPT'
#!/bin/bash
set -eu
test "$1" = --restricted
test "${!#}" = /var/lib/thebackup/clones/alice/cpmove-alice.tar
test "$(stat -c %u:%a "${!#}")" = 0:600
echo attempt >>/lab/calls
if test -e /lab/unconfirmed;then exit 1;fi
if [[ $# = 2 ]];then
 test ! -e /home/alice
 adduser -D alice
 echo "alice.example.test: alice" >>/etc/userdomains
 printf 'STARTDATE=333\nDNS=alice.example.test\nOWNER=initial\nPLAN=basic\n' >/var/cpanel/users/alice
else
 test "$#" = 3
 test "$2" = --skipaccount
 test -d /home/alice
fi
t=$(mktemp -d)
tar -xf "${!#}" -C "$t"
src=$t/cpmove-alice
test -d "$src/homedir/public_html"
test ! -e "$src/homedir/mail"
test ! -e "$src/homedir/cache"
test ! -e "$src/cron"
test ! -e "$src/homedir/private"
test -e "$src/homedir/etc/domain/account"
test -L "$src/homedir/link"
if test ! -e /lab/old;then
 test "$(readlink "$src/homedir/public_html/storage")" = ../etc/domain
 LC_ALL=C grep -aq $'public_html/\xe5\xe9\xea.txt' "${!#}"
fi
grep -q 'SELECT 42' "$src/mysql/alice_shop.sql"
cp -R "$src/homedir/." /home/alice/
chown -R alice:alice /home/alice
rm -rf -- "$t"
SCRIPT
 cat >/usr/local/cpanel/bin/whmapi1 <<'SH'
#!/bin/bash
set -eu
test "$1" = --output=json
test "$3" = user=alice
case "$2" in
 suspendacct) touch /var/cpanel/suspended/alice;;
 modifyacct) test "$4" = owner=root;sed -i 's/OWNER=initial/OWNER=root/' /var/cpanel/users/alice;;
 changepackage) test "$4" = pkg=standby;sed -i 's/PLAN=basic/PLAN=standby/' /var/cpanel/users/alice;;
 *) exit 1;;
esac
echo '{"metadata":{"result":1}}'
SH
 chmod 755 /usr/local/cpanel/{scripts/restorepkg,bin/whmapi1}
 cat >/lab/receive <<'COMMAND'
#!/bin/bash
set -eu
# A receiver of version 0.1.0 knows only the first command.
if test -e /lab/old && test "$SSH_ORIGINAL_COMMAND" != thebackup-clone-v1;then exit 1;fi
if test -e /lab/drop;then
 perl -e '$|=1;my $n=2300000;while($n>0){my $len=sysread(STDIN,my $buf,$n>65536?65536:$n);last unless $len;print $buf;$n-=$len}' | /usr/local/thebackup/thebackup clone-receive east
else
 exec /usr/local/thebackup/thebackup clone-receive east
fi
COMMAND
 chmod 700 /lab/receive
 thebackup clone-allow east --refresh alice bob
 /usr/sbin/sshd -h /tmp/hostkey -o ListenAddress=127.0.0.1 -o PasswordAuthentication=no -o PermitRootLogin=prohibit-password
 exit
fi
if [[ $1 = check ]];then
 test "$(cat /home/alice/public_html/index.html)" = initial
 test "$(cat /home/bob/marker)" = neighbour
 test -f /var/cpanel/suspended/alice
 grep -qx PLAN=standby /var/cpanel/users/alice
 grep -qx OWNER=root /var/cpanel/users/alice
 test "$(stat -c %u:%a /var/lib/thebackup/clones/alice)" = 0:700
 thebackup clone-status east alice | perl -MJSON::PP -0777 -ne 'my $r=decode_json($_);die unless !$r->{Pending} && $r->{Target}{Created} eq "333"'
 echo 'PASS: new account, selected mail settings, file exclusions, SQL dump, destination suspension, owner and package'
 exit
fi
if [[ $1 = source ]];then
 ssh-keygen -q -t ed25519 -N '' -f /root/.ssh/id_ed25519
 printf 'Host lab\n HostName 127.0.0.1\n IdentitiesOnly yes\n' >/root/.ssh/config
 adduser -D alice
 adduser -D partner
 printf 'STARTDATE=101\nDNS=alice.example.test\nOWNER=partner\nPLAN=basic\n' >/var/cpanel/users/alice
 printf 'STARTDATE=132\nDNS=partner.example.test\nOWNER=root\n' >/var/cpanel/users/partner
 mkdir -p /home/alice/{public_html,mail,cache,etc/domain}
 echo initial >/home/alice/public_html/index.html
 echo message >/home/alice/mail/message
 echo cached >/home/alice/cache/never
 echo active >/home/alice/etc/domain/account
 ln -s public_html/index.html /home/alice/link
 ln -s /home/bob/marker /home/alice/private
 ln -s ../etc/domain /home/alice/public_html/storage
 # A name in the old Greek encoding, as on many websites.
 echo greek >"/home/alice/public_html/"$'\xe5\xe9\xea.txt'
 dd if=/dev/urandom of=/home/alice/public_html/photos.bin bs=1048576 count=10 status=none
 cat >/usr/local/cpanel/scripts/pkgacct <<'SH'
#!/bin/bash
set -eu
u=${@: -2:1}
dest="${!#}/cpmove-$u"
mkdir -p "$dest"/{homedir,mysql,cp,cron}
cp -R "/home/$u/." "$dest/homedir/"
cp "/var/cpanel/users/$u" "$dest/cp/$u"
echo 'SELECT 42;' >"$dest/mysql/${u}_shop.sql"
echo 'private cron' >"$dest/cron/$u"
if test -f /lab/change;then sed -i 's/OWNER=partner/OWNER=root/' /var/cpanel/users/alice;fi
SH
 chmod 755 /usr/local/cpanel/scripts/pkgacct
 thebackup enrol alice /tmp/repo-alice --reseller
 thebackup enrol bob /tmp/repo-bob
 exit
fi
ctl(){ printf '%s' "$2"|su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
start(){
 thebackup serve 2>>/lab/server.log &
 pid=$!
 for i in $(seq 100);do if ctl root '{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
trap 'echo "clone assertion failed on line $LINENO";tail -5 /lab/server.log' ERR
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at ${BASH_LINENO[0]}";exit 1;fi; }
field(){ FIELD=$1 perl -MJSON::PP -0777 -ne 'my $o=decode_json($_);for(split /\./,$ENV{FIELD}){ $o=ref($o) eq "ARRAY"?$o->[$_]:$o->{$_} } print ref($o) eq "HASH" || ref($o) eq "ARRAY"?encode_json($o):$o//""'; }
status(){ ctl root "{\"Action\":\"status\",\"Account\":\"$account\"}"; }
job(){ status|field State.Jobs.0."$1"; }
waitjob(){
 for i in $(seq 300);do
  current=$(job State)
  if [[ $current = "$1" ]];then return;fi
  if [[ $current != Running && $current != Queued ]];then echo "got $current instead of $1";tail -6 /lab/server.log;exit 1;fi
  sleep .2
 done
 exit 1
}
runjob(){
 local g approval
 g=$(ctl root '{"Action":"groupJobs"}'|field Groups."$1")
 approval=$(ctl root "{\"Action\":\"previewGroup\",\"Group\":$g}" |field GroupPreview.Approval)
 local request="{\"Action\":\"runGroup\",\"Group\":$g,\"Approval\":\"$approval\",\"Confirmation\":\"standby\"}"
 deny ctl partner "$request"
 deny ctl root "$(printf %s "$request"|sed 's/"Confirmation":"standby"/"Confirmation":"other"/')"
 test "$(ctl root "$request"|field Batch.0.Queued)" = 1
}
account=alice
start
if [[ $1 = interrupt ]];then
 deny ctl alice '{"Action":"clonePeers"}'
 deny ctl partner '{"Action":"clonePeers"}'
 deny thebackup clone-add invalid '-oProxyCommand=bad'
 deny thebackup clone-receive east
 peer=$(ctl root '{"Action":"clonePeers"}'|field ClonePeers.0.Version)
 test "${#peer}" = 64
 for name in alice bob;do
  q=$(printf '{"Action":"saveGroup","Confirmation":"standby","Group":{"Plan":{"Name":"Standby %s","Scope":{"Parts":["account"],"Exclude":["cache"]}},"Clone":{"Peer":"standby","Version":"%s","Refresh":true,"Suspend":true,"Owner":"root","Package":"standby","Skip":["mail","cron"]},"Filter":{"Status":"active","Rows":[[{"Field":"account","Values":["%s"]}]]}}}' "$name" "$peer" "$name")
  deny ctl alice "$q"
  deny ctl root "${q/$peer/0000}"
  ctl root "$q" >/dev/null
 done
 # Nothing arrived yet, so the account may still change its owner.
 sed -i 's/OWNER=partner/OWNER=root/' /var/cpanel/users/alice
 runjob 0
 waitjob Failed
 sed -i 's/OWNER=root/OWNER=partner/' /var/cpanel/users/alice
 runjob 0
 waitjob Failed
 test -z "$(job Unconfirmed)"
 echo 'PASS: transfer interrupted after two complete blocks without a cPanel handoff, and a new owner before the first copy'
elif [[ $1 = initial ]];then
 source /tests/hook-lab.sh
 plan=$(ctl root '{"Action":"groupJobs"}'|field Groups.0.Plan.ID)
 add "Clone started" record cloneJob before all "$plan"
 add "Clone delivered" record cloneJob after all "$plan"
 add Before record clone before alice
 add After record clone after alice
 runjob 0
 waitjob Review
 for i in $(seq 100);do if [[ $(ctl root '{"Action":"groupRuns"}'|field GroupRuns.0.Phase) = Done ]];then break;fi;sleep .1;done
 test "$(wc -l </var/tmp/receipts/events)" = 4
 perl -MJSON::PP -ne '
 my $e=decode_json($_);
 die unless $e->{Event} eq (qw(cloneJob clone clone cloneJob))[$.-1];
 die unless $e->{When} eq ($.<3?"before":"after");
 if ($.==1){$id=$e->{JobID};die if $e->{Account} || $e->{Scheduled} || $e->{Definition}{Destinations}[0] ne "standby"}
 elsif ($.==4){die unless $e->{JobID} eq $id && $e->{Status} eq "Review" && $e->{Counts}{Review}==1 && $e->{Bytes}>0 && !$e->{Account}}
 else {die unless $e->{Account} eq "alice" && $e->{GroupRun} eq $id}' /var/tmp/receipts/events
 test "$(( $(job Clone.Bytes)-$(job Clone.Sent) ))" -ge 1048576
 test "$(job Clone.Skipped)" = 1
 if ctl partner '{"Action":"status","Account":"alice"}'|grep -qiE 'standby|applyclone|sendclone|"Action":"clone"';then exit 1;fi
 echo 'PASS: admin approval, clone hooks, strict role separation and resumed transfer using verified blocks'
elif [[ $1 = refresh ]];then
 echo updated >/home/alice/public_html/index.html
 old=$(job ID)
 plan=$(ctl root '{"Action":"groupJobs"}'|field Groups.0.Plan.ID)
 # A successful scheduled clone can activate a later backup. No user in
 # this isolated fixture matches the linked job, so it must end skipped.
 ctl root "$(printf '{"Action":"saveGroup","Group":{"Plan":{"Name":"After standby","Scope":{"Parts":["home"]}},"After":{"PlanID":"%s"},"Filter":{"Status":"active","Rows":[[{"Field":"account","Values":["carol"]}]]}}}' "$plan")" >/dev/null
 # Midnight must not pass during the test, so use a place where it is about noon.
 ZONE=$(printf 'Etc/GMT%+d' $((10#$(date -u +%H)-12)))
 export ZONE
 scheduled=$(ctl root '{"Action":"groupJobs"}'|perl -MJSON::PP -0777 -ne '
 my $g=decode_json($_)->{Groups}[0];$g->{Plan}{Times}=[{At=>"00:00",Calendar=>{Zone=>$ENV{ZONE}}}];
 print encode_json({Action=>"saveGroup",Confirmation=>"standby",Group=>$g})')
 ctl root "$scheduled" >/dev/null
 for i in $(seq 100);do if test "$(job ID)" != "$old";then break;fi;sleep .1;done
 test "$(job ID)" != "$old"
 waitjob Review
 for i in $(seq 100);do
  if [[ $(ctl root '{"Action":"groupRuns"}'|field GroupRuns.0.Status) = Skipped ]];then break;fi
  sleep .1
 done
 ctl root '{"Action":"groupRuns"}'|perl -MJSON::PP -0777 -ne '
 my ($child,$parent)=@{decode_json($_)->{GroupRuns}};
 die unless $child->{Status} eq "Skipped" && $child->{ParentRun} eq $parent->{ID} && $parent->{Scheduled} && $parent->{Status} eq "Review" && $parent->{Next}[0]{RunID} eq $child->{ID}'
 echo 'PASS: scheduled clone handoff launched the linked backup with a fresh membership check'
 id=$(job ID);stop;start
 test "$(job ID)" = "$id"
 test "$(job Clone.Refresh)" = 1
 test "$(job Clone.Sent)" -lt 3145728
 echo "PASS: incremental SSH refresh after restart, $(job Clone.Sent) of $(job Clone.Bytes) bytes sent"
elif [[ $1 = collision ]];then
 account=bob
 runjob 1
 waitjob Conflict
 account=alice
 ctl root '{"Action":"queueLimits","Limits":{"Paused":true,"Workers":2,"BackupWorkers":2}}' >/dev/null
 runjob 0
 waitjob Queued
 sed -i 's/OWNER=partner/OWNER=root/' /var/cpanel/users/alice
 ctl root '{"Action":"queueLimits","Limits":{"Paused":false,"Workers":2,"BackupWorkers":2}}' >/dev/null
 waitjob Conflict
 sed -i 's/OWNER=root/OWNER=partner/' /var/cpanel/users/alice
 touch /lab/change
 runjob 0
 waitjob Conflict
 rm /lab/change
 sed -i 's/OWNER=root/OWNER=partner/' /var/cpanel/users/alice
 echo 'PASS: unrelated account, queued owner change and packaging drift refused'
elif [[ $1 = uncertain ]];then
 runjob 0
 waitjob Partial
 test "$(job Unconfirmed)" = 1
 runjob 0
 waitjob Conflict
 echo 'PASS: unconfirmed cPanel handoff blocked a second restore until a receiver review'
elif [[ $1 = retry ]];then
 runjob 0
 waitjob Review
elif [[ $1 = older ]];then
 # The first version cannot take this name. It arrives when the name is gone.
 runjob 0
 waitjob Failed
 rm "/home/alice/public_html/"$'\xe5\xe9\xea.txt'
 runjob 0
 waitjob Review
 test "$(job Clone.Skipped)" = 2
 echo 'PASS: a receiver of version 0.1.0 still gets everything it understands'
elif [[ $1 = reused || $1 = domain ]];then
 runjob 0
 waitjob Conflict
elif [[ $1 = cancelled ]];then
 runjob 0
 for i in $(seq 600);do if test -e /lab/cancel;then break;fi;sleep .1;done
 test "$(job Stage)" = sendClone
 ctl root "{\"Action\":\"cancel\",\"Account\":\"alice\",\"ID\":\"$(job ID)\"}" >/dev/null
 waitjob Cancelled
elif [[ $1 = disabled ]];then
 runjob 0
 waitjob Failed
elif [[ $1 = unpaired ]];then
 # Tonight's run comes after somebody removed the pairing.
 ctl root "$(ctl root '{"Action":"groupJobs"}'|perl -MJSON::PP -0777 -ne '
 my $g=decode_json($_)->{Groups}[0];$g->{Plan}{Times}=[{At=>"23:59"}];
 print encode_json({Action=>"saveGroup",Confirmation=>"standby",Group=>$g})')" >/dev/null
 stop
 thebackup clone-disable standby
 touch -d "$(date -d "@$(($(date +%s)-86400))" +%Y-%m-%d) 23:00" /var/lib/thebackup/schedules-seen
 start
 for i in $(seq 200);do
  run=$(ctl root '{"Action":"groupRuns"}'|perl -MJSON::PP -0777 -ne 'my $r=decode_json($_)->{GroupRuns}[0];print "$r->{Scheduled} $r->{Status} $r->{Counts}{Failed}"')
  if [[ $run = '1 Failed 1' ]];then break;fi
  sleep .1
 done
 test "$run" = '1 Failed 1' || { echo "last run: $run";exit 1; }
 test "$(job State)" = Conflict
 echo 'PASS: a scheduled clone without its pairing shows up in Run history'
else exit 1;fi
test "$(status|field State.Points)" = ""
