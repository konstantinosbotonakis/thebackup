#!/bin/bash
# Called only by the two isolated hosts in tests/recovery.sh.
set -Eeuo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/{users,suspended} /storage /separate
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
umask 077
for u in partner alice bob;do
 adduser -D "$u"
 printf 'USER=%s\nSTARTDATE=101\nDNS=%s.test\nOWNER=partner\n' "$u" "$u" >"/var/cpanel/users/$u"
done
echo sibling >/home/bob/untouched
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
test "${@: -2:1}" = alice
dest="${!#}/cpmove-alice"
mkdir -p "$dest"/{homedir/public_html,cp}
cp /home/alice/site "$dest/homedir/public_html/index.html"
cp /var/cpanel/users/alice "$dest/cp/alice"
SCRIPT
cat >/usr/local/cpanel/scripts/restorepkg <<'SCRIPT'
#!/bin/bash
set -eu
test -e /.dockerenv
test "$#" = 2 && test "$1" = --restricted
test ! -e /var/cpanel/users/alice
test ! -e /home/alice
mkdir -m 700 /lab/incoming
tar -xf "$2" -C /lab/incoming
src=/lab/incoming/cpmove-alice
grep -qx USER=alice "$src/cp/alice"
grep -qx first "$src/homedir/public_html/index.html"
adduser -D -u 17511 alice
cp -R "$src/homedir/." /home/alice/
chown -R alice:alice /home/alice
sed 's/STARTDATE=101/STARTDATE=404/' "$src/cp/alice" >/var/cpanel/users/alice
echo called >>/lab/transfers
SCRIPT
chmod 755 /usr/local/cpanel/scripts/{pkgacct,restorepkg}
ctl(){ printf '%s' "$2"|su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
start(){
 thebackup serve 2>>/lab/server.log &
 pid=$!
 for i in $(seq 140);do if ctl root '{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 tail -5 /lab/server.log;exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
trap 'echo "history host check failed at $LINENO";if test -f /lab/server.log;then tail -6 /lab/server.log;fi' ERR
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at ${BASH_LINENO[0]}";exit 1;fi; }
field(){ FIELD=$1 perl -MJSON::PP -0777 -ne 'my $o=decode_json($_);for(split /\./,$ENV{FIELD}){ $o=ref($o) eq "ARRAY"?$o->[$_]:$o->{$_} } print $o//""'; }
status(){ ctl "$1" '{"Action":"status","Account":"alice"}'; }
histories(){ ctl "$1" '{"Action":"histories","Account":"alice"}'; }
vault(){ thebackup vault "$1" /storage/vault /separate/vault.key "${@:2}"; }
waitjob(){
 local state
 for i in $(seq 320);do
  result=$(status root)
  state=$(printf %s "$result"|perl -MJSON::PP -0777 -ne 'my $v=decode_json($_);print ($v->{Recovery}?$v->{Recovery}{LastCreation}{State}:$v->{State}{Jobs}[0]{State})')
  if [[ $state = "$1" ]];then return;fi
  if [[ $state != Queued && $state != Running ]];then echo "got $state expected $1";tail -5 /lab/server.log;exit 1;fi
  sleep .2
 done
 exit 1
}
capture(){ ctl root '{"Action":"backup","Account":"alice"}' >/dev/null;waitjob Completed; }
point(){ status root|field State.Points.0.ID; }
switch_request(){
 histories root|ACTION=$1 CREATED=$2 perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Histories};
 my ($row)=grep { $_->{Created} eq $ENV{CREATED} } @{$d->{Entries}};
 my ($profile)=grep {$_->{Name} eq "cold"} @{$d->{Destinations}||[]};
 my $new=$ENV{ACTION} eq "separateHistory";
 my $approval=$new?$profile->{Approval}:$row->{Select};
 die unless $row&&length($approval)==64;
 print encode_json({Action=>$ENV{ACTION},Account=>"alice",ID=>$row->{ID},Approval=>$approval,Confirmation=>"alice",Destination=>$new?"cold":""});'
}
source_request(){
 histories root|ACTION=$1 CREATED=$2 TARGET=${3:-} POINT=${4:-} ITEM=${5:-} perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Histories};
 my ($row)=grep { $_->{Created} eq $ENV{CREATED} } @{$d->{Entries}};
 die unless $row;
 print encode_json({Action=>$ENV{ACTION},Account=>"alice",Approval=>$d->{Revision},HistoryID=>$row->{ID},Target=>$ENV{TARGET},ID=>$ENV{POINT},Path=>$ENV{ITEM}});'
}
activation(){
 status root|perl -MJSON::PP -0777 -ne '
 my $v=decode_json($_)->{Recovery};die unless $v->{Ready} && !$v->{ResellerRetained};
 print encode_json({Action=>"activateRecovery",ID=>"alice",Account=>"alice",Approval=>$v->{Approval},Rebind=>$v->{IdentityChanged},Reviewed=>$v->{LastCreation}{ID}//""});'
}
extract(){
 local id
 id=$(ctl root "$(source_request historyPoints "$1" "${2:-}")"|field HistoryPoints.0.ID)
 test "${#id}" = 64
 ctl root "$(source_request historyDownload "$1" "${2:-}" "$id" homedir/public_html/index.html)"
}
record(){
 printf 'USER=alice\nSTARTDATE=%s\nDNS=%s.test\nOWNER=partner\n' "$1" "$2" >/var/cpanel/users/alice
 echo "$2" >/home/alice/site
}
snapshot_hash(){
 (cd /storage;find first mirror -type f -print0|sort -z|xargs -0 sha256sum)|sha256sum
}
if [[ $1 = orphan || $1 = absent || $1 = orphan-sftp ]];then source /tests/orphan-retention.sh;exit;fi
if [[ $1 = source ]];then
 test ! -f /separate/vault.key
 head -c 36 /dev/urandom|base64 >/separate/vault.key
 echo '{"cold":"/storage/accounts"}' >/etc/thebackup/destinations
 echo 'AWS_DEFAULT_REGION=eu-central-1' >/etc/thebackup/alice.env
 record 101 first
 thebackup enrol alice /storage/first --reseller
 thebackup add-copy alice mirror /storage/mirror
 start
 ctl root '{"Action":"policy","Account":"alice","OnDemand":true,"DatabaseRecovery":true,"MailRules":{"Mailbox":true}}' >/dev/null
 capture
 p1=$(point)
 first_id=$(histories root|field Histories.Entries.0.ID)
 test "${#first_id}" = 64
 ctl alice "$(printf '{"Action":"download","Account":"alice","ID":"%s","Path":"homedir/public_html/index.html"}' "$p1")" >/dev/null
 waitjob Completed
 download=$(printf '{"Action":"fetch","Account":"alice","ID":"%s"}' "$(printf %s "$result"|field State.Jobs.0.ID)")
 test "$(ctl alice "$download")" = first
 deny histories partner
 deny histories bob
 deny histories alice
 deny switch_request separateHistory 101
 original=$(snapshot_hash)
 record 202 second
 deny status alice
 deny status partner
 deny ctl alice "$download"
 test "$(ctl root '{"Action":"list"}'|field Accounts.0.Changed)" = 1
 q=$(switch_request separateHistory 101)
 deny ctl alice "$q"
 deny ctl partner "$q"
 deny ctl root "$(printf %s "$q"|sed 's/"Confirmation":"alice"/"Confirmation":"bob"/')"
 record 203 changed
 deny ctl root "$q"
 record 202 second
 touch /var/cpanel/suspended/alice
 deny ctl root "$q"
 rm /var/cpanel/suspended/alice
 # Browser fixture ready
 ctl root "$q" >/dev/null
 deny ctl root "$q"
 deny status partner
 deny ctl alice "$download"
 status alice|perl -MJSON::PP -0777 -ne 'my $v=decode_json($_)->{State};die if $v->{OnDemand}||$v->{DatabaseRecovery}||$v->{MailRules}{Mailbox}||@{$v->{Points}||[]}||@{$v->{Jobs}||[]}'
 if ctl alice '{"Action":"list"}'|grep -E 'HistoryCount|Changed|PreviousDomain|first.test';then exit 1;fi
 deny ctl alice "$(printf '{"Action":"browse","Account":"alice","ID":"%s","Path":"homedir"}' "$p1")"
 capture
 p2=$(point)
 test "$p2" != "$p1"
 stop;start
 test "$(extract 101)" = first
 test "$(extract 101 mirror)" = first
 mv /storage/first /storage/offline
 deny ctl root "$(source_request historyPoints 101)"
 test "$(extract 101 mirror)" = first
 mv /storage/offline /storage/first
 test "$(extract 202)" = second
 previous=$(source_request historyDownload 101 "" "$p1" homedir/public_html/index.html)
 deny ctl alice "$previous"
 deny ctl partner "$previous"
 deny ctl bob "$previous"
 deny ctl root "$(source_request historyDownload 101 "" "$p2" homedir/public_html/index.html)"
 deny ctl root "$(source_request historyDownload 101 "" "$p1" ../outside)"
 ctl root "$(source_request historyBrowse 101 "" "$p1" homedir/public_html)" |grep -q index.html
 ctl root "$(source_request historyDownload 101 "" "$p1")" >/lab/first.tar.gz
 test "$(tar -xOzf /lab/first.tar.gz cpmove-alice/homedir/public_html/index.html)" = first
 # Exercise the actual CGI form, including an attempted cross-user POST.
 approval=$(histories root|field Histories.Revision)
 form="history=$first_id&approval=$approval&account=alice&id=$p1&copy=&path=homedir%2Fpublic_html%2Findex.html"
 for user in root alice partner;do
  printf %s "$form"|su -s /bin/sh "$user" -c "REMOTE_USER=$user SERVER_PROTOCOL=HTTP/1.1 REQUEST_METHOD=POST HTTP_HOST=lab.example HTTPS=on HTTP_ORIGIN=https://lab.example CONTENT_TYPE=application/x-www-form-urlencoded CONTENT_LENGTH=${#form} /usr/local/thebackup/thebackup panel" >"/lab/$user.response"
 done
 grep -qi 'Content-Disposition: attachment' /lab/root.response
 grep -qx first /lab/root.response
 for user in alice partner;do
  grep -qi '^Status: 403' "/lab/$user.response"
  if grep -q 'first' "/lab/$user.response";then exit 1;fi
 done
 test "$(snapshot_hash)" = "$original"
 echo 'PASS: repeated UID, distinct keys, browse, individual download, full package, secondary and byte-identical old repositories'
 echo 'AWS_DEFAULT_REGION=us-west-2' >/etc/thebackup/alice.env
 stop;start
 record 303 third
 q=$(switch_request separateHistory 202)
 ctl root "$q" >/dev/null
 capture
 p3=$(point)
 test "$p3" != "$p2"
 test "$(histories root|field Histories.Entries.2.ID)" = "$first_id"
 deny ctl root "$previous"
 q=$(switch_request selectHistory 101)
 deny ctl alice "$q"
 ctl root '{"Action":"queueLimits","Limits":{"Paused":true,"Workers":2,"BackupWorkers":2}}' >/dev/null
 ctl root '{"Action":"check","Account":"alice"}' >/dev/null
 deny ctl root "$q"
 ctl root "$(printf '{"Action":"cancel","Account":"alice","ID":"%s"}' "$(status root|field State.Jobs.0.ID)")" >/dev/null
 ctl root '{"Action":"queueLimits","Limits":{"Paused":false,"Workers":2,"BackupWorkers":2}}' >/dev/null
 ctl root "$q" >/dev/null
 deny status alice
 deny status partner
 test "$(status root|field Recovery.PreviousCreated)" = 101
 test "$(status root|field Recovery.CurrentCreated)" = 303
 test "$(histories root|field Histories.Entries.1.Matches)" = 1
 deny switch_request separateHistory 101
 test "$(extract 303)" = third
 stop;start
 test "$(extract 202)" = second
 test "$(extract 101 mirror)" = first
 activate=$(activation)
 deny ctl alice "$activate"
 deny ctl root "$(printf %s "$activate"|sed 's/"Rebind":true/"Rebind":false/')"
 record 304 changed
 deny ctl root "$activate"
 record 303 third
 # Re-select the third history while the first is still held.
 ctl root "$(switch_request selectHistory 303)" >/dev/null
 deny ctl root "$activate"
 ctl root "$(activation)" >/dev/null
 test "$(point)" = "$p3"
 test "$(status root|field State.ExpiryHold)" = 1
 test "$(histories root|field Histories.Entries.0.Created)" = 303
 deny ctl alice "$download"
 deny status partner
 test "$(snapshot_hash)" = "$original"
 grep -qx 'AWS_DEFAULT_REGION=eu-central-1' "/etc/thebackup/$first_id.env"
 test "$(stat -c %u:%a "/etc/thebackup/$first_id.env")" = 0:600
 echo 'PASS: three histories survive restart, busy queue blocked, stale rebind refused, held selection reversible, separate storage environments'
 vault init
 vault backup
 test "$(snapshot_hash)" = "$original"
 test "$(cat /home/bob/untouched)" = sibling
 exit
fi
test "$1" = destination
point_id=$(vault points|field 0.ID)
vault inspect "$point_id"|perl -MJSON::PP -0777 -ne 'my $d=decode_json($_);die unless $d->{Accounts}[0]{HistoryCount}==2'
vault import "$point_id" --confirm-empty-host >/dev/null
test "$(find /etc/thebackup -name '*.key'|wc -l)" = 4
test "$(find /etc/thebackup -name '*.env'|wc -l)" = 3
start
deny status alice
test "$(extract 303)" = third
test "$(extract 202)" = second
test "$(extract 101)" = first
test "$(extract 101 mirror)" = first
echo 'PASS: replacement host imported all three encrypted histories including the copy and separate credentials'
mv /var/cpanel/users/alice /lab/old-user
sed -i 's/^alice:/retired:/' /etc/passwd /etc/group /etc/shadow
deny ctl root "$(switch_request selectHistory 101)"
mv /home/alice /lab/former
ctl root "$(switch_request selectHistory 101)" >/dev/null
request=$(ctl root '{"Action":"accountPoints","Account":"alice","Target":"mirror"}'|perl -MJSON::PP -0777 -ne '
 my $v=decode_json($_)->{AccountPoints}{Points}[0];die unless $v->{ID};print encode_json({Action=>"restoreMissing",Account=>"alice",Confirmation=>"alice",ID=>$v->{ID},Approval=>$v->{Approval},Target=>"mirror"});')
ctl root "$request" >/dev/null
waitjob Review
test "$(cat /home/alice/public_html/index.html)" = first
test "$(cat /lab/transfers)" = called
deny status alice
deny status partner
deny switch_request selectHistory 303
ctl root "$(activation)" >/dev/null
test "$(status alice|field State.ExpiryHold)" = ""
test "$(status alice|field State.DatabaseRecovery)" = 1
test "$(histories root|field Histories.Entries.0.Origin.Created)" = 101
test "$(histories root|field Histories.Entries.0.Origin.Domain)" = first.test
test "$(histories root|field Histories.Entries.0.Created)" = 404
test "$(status root|field State.ExpiryHold)" = 1
deny status partner
test "$(extract 202)" = second
test "$(extract 303)" = third
test "$(cat /home/bob/untouched)" = sibling
echo 'PASS: original package recovered from a historical mirror on a fresh host, reviewed rebind, former reseller excluded and neighbour intact'
