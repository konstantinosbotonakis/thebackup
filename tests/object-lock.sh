#!/bin/bash
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
test ! -e /lab
for binary in /thebackup /restic /suites/storage.test /suites/job.test /vgw;do test -x "$binary";done
umask 077
mkdir -p /lab/{s3,versions,iam} /etc/thebackup /var/lib/thebackup /run/thebackup /usr/local/{thebackup,cpanel/scripts} /var/cpanel/users
chmod 700 /lab /etc/thebackup /var/lib/thebackup
export ROOT_ACCESS_KEY=labstore
ROOT_SECRET_KEY=$(head -c 36 /dev/urandom|base64)
export ROOT_SECRET_KEY
/vgw --port 127.0.0.1:19011 --iam-dir /lab/iam posix --versioning-dir /lab/versions /lab/s3 >/lab/gateway.log 2>&1 &
server=$!
trap 'if [[ -n ${pid:-} ]];then kill "$pid";wait "$pid";fi;kill "$server";wait "$server" || test $? = 143' EXIT
for i in $(seq 100);do if (echo >/dev/tcp/127.0.0.1/19011) 2>/dev/null;then break;fi;sleep .1;done
kill -0 "$server"
export TEST_LOCK_LAB=1
bash /tests/go.sh storage TestLockedProvider
export PATH=/usr/local/thebackup:$PATH
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
chmod 755 /run/thebackup /usr/local/thebackup /usr/local/thebackup/thebackup
for u in alice partner bob;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\nDNS=%s.test\n' "$u" >"/var/cpanel/users/$u"
done
printf '{"primary":"/srv/primary","safe":"s3:http://127.0.0.1:19011/protected/accounts"}\n' >/etc/thebackup/destinations
printf 'AWS_ACCESS_KEY_ID=%s\nAWS_SECRET_ACCESS_KEY=%s\n' "$ROOT_ACCESS_KEY" "$ROOT_SECRET_KEY" >/etc/thebackup/alice.env
mkdir -p /srv/primary
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
account=${@: -2:1}
[[ $account = alice || $account = bob ]]
dest="${!#}/cpmove-$account/homedir"
mkdir -p "$dest"
cp /lab/account "$dest/account"
echo capture >>/lab/captures
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct
echo 'original account' >/lab/account
ctl(){ printf '%s' "$2"|su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at line ${BASH_LINENO[0]}";exit 1;fi; }
start(){
 thebackup serve 2>>/lab/server.log &
 pid=$!
 for i in $(seq 100);do if ctl root '{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
storage(){ ctl root '{"Action":"storage"}'; }
revision(){
 storage|perl -MJSON::PP -0777 -ne 'my ($p)=grep {$_->{Name} eq "safe"} @{decode_json($_)->{Storage}{Profiles}};die unless $p->{Version};print $p->{Version}'
}
policy(){
 printf '{"Action":"saveStorage","Approval":"%s","Confirmation":"LOCK safe %s","Profile":{"Name":"safe","LockDays":%d,"Mode":"%s","Connections":2}}' "$(revision)" "$1" "$1" "$2"
}
waitjob(){
 for n in $(seq 500);do
  status=$(ctl root "$(printf '{"Action":"status","Account":"%s"}' "${2:-alice}")")
  current=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]]; then echo "got $current instead of $1";tail -6 /lab/server.log;exit 1;fi
  sleep .25
 done
 exit 1
}
start
req=$(policy 3 active)
deny ctl root "$(printf %s "$req"|sed 's/LOCK safe 3/bad/')"
deny ctl partner "$req"
ctl root "$req" >/dev/null
deny ctl root "$(policy 2 active)"
deny ctl root "$(policy 0 active)"
stop
thebackup enrol alice s3:http://127.0.0.1:19011/protected/accounts/alice --reseller
start
backup='{"Action":"backup","Account":"alice"}'
ctl root "$backup" >/dev/null
waitjob Completed
echo 'PASS: protected primary backup, explicit lock confirmation and no policy downgrade'
# Protected browser fixture ready
setref(){
 thebackup locked-sets alice |perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);die unless $d->{Default}{Days}==1 && @{$d->{Sets}};print $d->{Sets}[0]{ID}'
}
bash /tests/go.sh job TestAbsentProtectedCapture
original=$(setref)
snap=$(thebackup locked-points alice "$original"|perl -MJSON::PP -0777 -ne '
 my $s=decode_json($_)->{Set};die unless $s->{Objects}>=5 && @{$s->{Points}}==1;print $s->{Points}[0]{ID}')
test "${#original}" = 64
test "${#snap}" = 64
folder=$(thebackup recover-locked alice "$original" "$snap")
grep -qx 'original account' "$folder/homedir/account"
echo 'PASS: rebuilt only pinned versions, verified the encrypted data and recovered the original file'
ctl root '{"Action":"policy","Account":"alice","Retention":{"Last":2}}' >/dev/null
for n in 2 3;do
 printf "account generation %s\n" "$n" >/lab/account
 ctl root "$backup" >/dev/null
 waitjob Completed
done
thebackup points alice|perl -MJSON::PP -0777 -ne 'die unless @{decode_json($_)}==3;'
echo 'PASS: automatic expiry kept three protected points under a two-point policy'
bash /tests/go.sh storage TestHiddenVersions
thebackup locked-sets alice|ORIGINAL="$original" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);die unless @{$d->{Sets}}==3 && grep {$_->{ID} eq $ENV{ORIGINAL}} @{$d->{Sets}};'

deny thebackup points alice
folder=$(thebackup recover-locked alice "$original" "$snap")
grep -qx 'original account' "$folder/homedir/account"
deny thebackup points alice
test -z "$(find /var/lib/thebackup -name 's3restore-*' -print -quit)"
echo 'PASS: recovered from hidden versions while the latest repository stayed damaged'
# Damaged browser fixture ready
lock_request(){
 local v
 v=$(storage|TARGET="$1" ACCOUNT="$2" perl -MJSON::PP -0777 -ne '
 my ($r)=grep {$_->{Account} eq $ENV{ACCOUNT} && $_->{Label} eq $ENV{TARGET}} @{decode_json($_)->{Storage}{Repositories}};die unless $r->{Version};print $r->{Version}')
 printf '{"Action":"lockedSets","Account":"%s","Target":"%s","Approval":"%s","ID":"%s"}' "$2" "$1" "$v" "${3:-}"
}
download(){
 printf %s "$1"|PT="$2" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);$d->{Action}="downloadArchive";$d->{LockSet}=$d->{ID};$d->{ID}=$ENV{PT};$d->{Format}="tar.gz";print encode_json($d);'
}
check_download(){
 local job
 job=$(printf %s "$status"|perl -MJSON::PP -0777 -ne 'my $j=decode_json($_)->{State}{Jobs}[0];die unless $j->{CanFetch} && $j->{LockSet};print $j->{ID}')
 local fetch
 fetch=$(printf '{"Action":"fetch","Account":"alice","ID":"%s"}' "$job")
 deny ctl alice "$fetch"
 deny ctl partner "$fetch"
 ctl root "$fetch" >/lab/restored.tar.gz
 tar -xOzf /lab/restored.tar.gz cpmove-alice/homedir/account|grep -qx 'original account'
}
req=$(lock_request "" alice)
detail=$(lock_request "" alice "$original")
dl=$(download "$detail" "$snap")
for actor in bob alice partner;do
 deny ctl "$actor" "$req"
 deny ctl "$actor" "$dl"
 deny ctl "$actor" "$(printf %s "$dl"|sed 's/"Format"/"Path":"homedir","Format"/')"
done
deny ctl root "$(printf %s "$dl"|sed 's/"LockSet":"[^"]*"/"LockSet":"invalid"/')"
deny ctl root "$(download "$detail" "$(printf 'a%.0s' {1..64})")"
ctl root "$detail" >/lab/details
if grep -qE '127[.]0[.]0[.]1|VersionId|/accounts/|thebackup/sets|AWS_|"Entries":\[' /lab/details;then exit 1;fi
ctl root "$(policy 3 readonly)" >/dev/null
deny ctl root "$req"
deny ctl root "$dl"
detail=$(lock_request "" alice "$original")
dl=$(download "$detail" "$snap")
ctl root "$dl" >/dev/null
waitjob Completed
check_download
for actor in alice partner;do
 ctl "$actor" '{"Action":"status","Account":"alice"}' | perl -MJSON::PP -0777 -ne '
 my $j=decode_json($_)->{State}{Jobs}[0];die if $j->{LockSet} || $j->{CanFetch} || $j->{Point} || $j->{Result};'
done
ctl root "$(policy 3 disabled)" >/dev/null
deny ctl root "$(lock_request "" alice)"
deny thebackup locked-sets alice
deny thebackup recover-locked alice "$original" "$snap"
ctl root "$(policy 3 readonly)" >/dev/null
stop
start
check_download
test -z "$(find /var/lib/thebackup -name 's3restore-*' -print -quit)"
echo 'PASS: root-only WHM archive recovery from hidden versions, read-only source, grant isolation, stale selection and disabled storage'
# A job-level requirement must work when the protected destination is a copy.
ctl root "$(policy 3 active)" >/dev/null
cp /etc/thebackup/alice.env /etc/thebackup/bob.env
ctl root '{"Action":"enrol","Account":"bob","Destination":"primary"}' >/dev/null
plan='{"Action":"savePlan","Account":"bob","Plan":{"Name":"Protected archive","LockDays":9,"Retention":{"Last":2,"Daily":7},"Scope":{"Parts":["account"],"Format":"tar.gz"}}}'
deny ctl root "$(printf %s "$plan"|sed 's/"LockDays":9/"LockDays":8/')"
planid=$(ctl root "$plan"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[0]{ID}')
capture=$(printf '{"Action":"backup","Account":"bob","PlanID":"%s"}' "$planid")
before=$(wc -l </lab/captures)
ctl root "$capture" >/dev/null
waitjob Failed bob
test "$(wc -l </lab/captures)" = "$before"
ctl root "$(printf '{"Action":"attachStorage","Account":"bob","Target":"reserve","Destination":"safe","Approval":"%s"}' "$(revision)")" >/dev/null
bash /tests/go.sh storage TestLabGovernance
ctl root "$capture" >/dev/null
waitjob Failed bob
test "$(wc -l </lab/captures)" = "$before"
bash /tests/go.sh storage TestLabCompliance
echo 'PASS: job protection refused missing and downgraded destinations before reading source data'
echo 'second account' >/lab/account
ctl root "$capture" >/dev/null
waitjob Completed bob
lookup=$(lock_request reserve bob)
ref=$(ctl root "$lookup"|perl -MJSON::PP -0777 -ne 'my $a=decode_json($_)->{Protected}{Sets};die unless @$a==1;print $a->[0]{ID}')
deny thebackup locked-points alice "$ref"
deny thebackup locked-points bob "$original" reserve
req=$(lock_request reserve bob "$ref")
id=$(ctl root "$req"|perl -MJSON::PP -MTime::Piece -0777 -ne '
 my $d=decode_json($_)->{Protected}{Set};
 my $until=Time::Piece->strptime($d->{Until},"%Y-%m-%dT%H:%M:%SZ");
 die unless $until->epoch-time()>8*86400;
 my $p=$d->{Points}[0];die unless $p->{Archive}{Snapshot} && $p->{LockDays}==9;print $p->{ID};')
ctl root "$(download "$req" "$id")" >/dev/null
waitjob Completed bob
fetch=$(printf %s "$status"|perl -MJSON::PP -0777 -ne '
 my $j=decode_json($_)->{State}{Jobs}[0];die unless $j->{CanFetch} && $j->{Target} eq "reserve";
 print encode_json({Action=>"fetch",ID=>$j->{ID},Account=>"bob"});')
ctl root "$fetch" >/lab/bob.tar.gz
tar -xOzf /lab/bob.tar.gz cpmove-bob/homedir/account|grep -qx 'second account'
echo 'PASS: job window extended a protected secondary, recovered its compressed archive with distinct keys and rejected cross-account set IDs'
echo 'updated second account' >/lab/account
ctl root "$capture" >/dev/null
waitjob Completed bob
folder=$(thebackup recover-locked bob "$ref" "$id" reserve)
grep -qx 'second account' "$folder/homedir/account"
ctl root "$lookup"|perl -MJSON::PP -0777 -ne 'die unless @{decode_json($_)->{Protected}{Sets}}==2;'
if grep -qF -f <(printf '%s\n' "$ROOT_SECRET_KEY") /lab/server.log;then exit 1;fi
test -z "$(find /var/lib/thebackup -name 's3restore-*' -print -quit)"
echo 'PASS: older set recovered after later incremental changes with no staging residue'
