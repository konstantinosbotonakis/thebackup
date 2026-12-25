#!/bin/bash
# Real elapsed time, private accounts and repositories, no network or delivery.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
user=${@: -2:1}
dest="${!#}/cpmove-$user/homedir/site"
mkdir -p "$dest"
echo "synthetic $user" >"$dest/index.php"
while test -e "/lab/block-$user";do sleep .1;done
SCRIPT
# Replace only the isolated container's delivery command.
rm -f /usr/sbin/sendmail
cat >/usr/sbin/sendmail <<'SCRIPT'
#!/bin/sh
set -eu
test "$*" = "-i -t"
cat >>/lab/captured
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct /usr/sbin/sendmail
thebackup enrol alice /tmp/store-alice --reseller
thebackup enrol bob /tmp/store-bob
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
start(){
 thebackup serve 2>>/lab/log &
 pid=$!
 for i in $(seq 100); do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop;fi' EXIT
trap 'echo "monitor assertion failed at line $LINENO";tail -5 /lab/log' ERR
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected success at line ${BASH_LINENO[0]}";exit 1;fi; }
view(){ ctl root '{"Action":"monitoring"}'; }
addplan(){
 ctl root "$(printf '{"Account":"%s","Action":"savePlan","Plan":{"Name":"%s","Scope":{"Parts":["home"]},"Monitor":%s}}' "$1" "$2" "$3")" |
  perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[-1]{ID}'
}
backup(){
 ctl root "$(printf '{"Account":"%s","Action":"backup","Enqueue":true,"PlanID":"%s"}' "$1" "$2")" >/dev/null
}
settle(){
 for n in $(seq 160);do
  if ctl root '{"Action":"queue"}' |perl -MJSON::PP -0777 -ne 'exit(@{decode_json($_)->{Queue}{Items}} ? 1:0)';then return;fi
  sleep .25
 done
 exit 1
}
start
# Browser fixture ready
if [[ "${1:-}" = activity ]];then source /tests/activity.sh;exit;fi
mail='{"Action":"saveMonitorDelivery","Delivery":{"Email":"audit@example.invalid","Frequency":"immediate"}}'
for u in alice partner;do
 deny ctl "$u" '{"Action":"monitoring"}'
 deny ctl "$u" "$mail"
done
deny ctl root '{"Action":"saveMonitorDelivery","Delivery":{"Email":"unsafe@example.invalid\nBcc: other@example.invalid","Frequency":"immediate"}}'
deny ctl root '{"Action":"policy","Account":"alice","Monitor":{"RunMinutes":721}}'
ctl root "$mail" >/dev/null
deny ctl root "$mail"
test "$(stat -c '%U:%a' /etc/thebackup/monitor-delivery)" = root:600
ctl root '{"Action":"policy","Account":"alice","Monitor":{"GapMinutes":1440}}' >/dev/null
waiting=$(addplan alice "Waiting site" '{"WaitMinutes":1,"LimitMinutes":20}')
missing=$(addplan bob "Nightly private" '{"GapMinutes":1}')
ctl root '{"Action":"saveGroup","Group":{"Plan":{"Name":"Shared web","Scope":{"Parts":["home"]},"Monitor":{"RunMinutes":1,"GapMinutes":30}},"Filter":{"Status":"active","All":true}}}' >/dev/null
group=$(ctl root '{"Action":"groupJobs"}'|perl -MJSON::PP -0777 -ne 'print encode_json(decode_json($_)->{Groups}[0])')
approval=$(ctl root "$(printf '{"Action":"previewGroup","Group":%s}' "$group")"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{GroupPreview}{Approval}')
touch /lab/block-alice
ctl root "$(printf '{"Action":"runGroup","Group":%s,"Approval":"%s"}' "$group" "$approval")"|perl -MJSON::PP -0777 -ne 'die unless grep($_->{Queued},@{decode_json($_)->{Batch}})==2'
backup alice "$waiting"
for u in alice partner;do
 status=$(ctl "$u" '{"Action":"status","Account":"alice"}')
 [[ $status != *Monitor* && $status != *LimitMinutes* && $status != *audit@example.invalid* && $status != *'Shared web'* ]]
done
test ! -e /lab/captured
echo 'PASS: root-only policies, recipient and monitor privacy, stale update and deadline guards'
for n in $(seq 105);do
 if view |perl -MJSON::PP -0777 -ne 'my $m=decode_json($_)->{Monitoring};exit($m->{Critical}==3 && !$m->{Sending} && $m->{Last}{Status} eq "Accepted" ? 0:1)' &&
  grep -q 'Running too long: 1' /lab/captured && grep -q 'Waiting too long: 1' /lab/captured && grep -q 'Missing backups: 1' /lab/captured;then break;fi
 sleep 1
done
view |perl -MJSON::PP -0777 -ne '
 my $m=decode_json($_)->{Monitoring};
 die unless $m->{Critical}==3 && @{$m->{Rows}}==5;
 my %alerts=map {$_->{Name}."/".$_->{Account}=>join(",",@{$_->{Alerts}})} @{$m->{Rows}};
 die unless $alerts{"Waiting site/alice"} eq "waiting" && $alerts{"Shared web/alice"} eq "running" && $alerts{"Nightly private/bob"} eq "missing" && !$alerts{"Shared web/bob"};'
grep -q 'To: audit@example.invalid' /lab/captured
for text in 'Running too long' 'Waiting too long' 'Missing backups';do test "$(grep -c "$text: 1" /lab/captured)" = 1;done
if grep -E 'alice|bob|private|homedir|/tmp|Shared web|Waiting site' /lab/captured;then exit 1;fi
echo 'PASS: real elapsed critical alerts for an overdue job, a running group member and a queued job, only counts delivered'
rm /lab/block-alice
settle
for n in $(seq 30);do
 if view|perl -MJSON::PP -0777 -ne 'my $m=decode_json($_)->{Monitoring};exit($m->{Critical}==1 && @{$m->{Recent}}==2 ? 0:1)';then break;fi
 sleep .5
done
test "$(stat -c '%U:%a' /var/lib/thebackup/monitor-state)" = root:600
count=$(wc -c </lab/captured)
stop;start
backup bob ""
settle
view |perl -MJSON::PP -0777 -ne 'my $m=decode_json($_)->{Monitoring};die unless $m->{Critical}==1 && @{$m->{Recent}}==2 && $m->{Rows}[0]{Name} eq "Nightly private"'
test "$(wc -c </lab/captured)" = "$count"
backup bob "$missing"
settle
for n in $(seq 30);do
 if view|perl -MJSON::PP -0777 -ne 'my $m=decode_json($_)->{Monitoring};exit(!$m->{Critical} && @{$m->{Recent}}==3 ? 0:1)';then break;fi
 sleep .5
done
view|perl -MJSON::PP -0777 -ne 'my $m=decode_json($_)->{Monitoring};die unless !$m->{Critical} && @{$m->{Recent}}==3'
test "$(wc -c </lab/captured)" = "$count"
echo 'PASS: another full backup cannot hide a missed job, restart suppression and real recovery clear the correct issues'
# The recovery vault uses the same address. It writes once when it stops and
# once when it works again, also with a restart in between.
(umask 077;head -c 36 /dev/urandom|base64 >/lab/vault.key)
thebackup vault init /lab/vault /lab/vault.key
thebackup vault schedule /lab/vault /lab/vault.key off
vault(){
 ctl root '{"Action":"vaultBackup"}' >/dev/null
 for n in $(seq 120);do if [[ $(ctl root '{"Action":"vaultStatus"}') = *"\"Status\":\"$1\""* ]];then sleep 1;return;fi;sleep .25;done
 exit 1
}
letters(){ grep -c "The recovery vault was $1updated at" /lab/captured||:; }
vault Completed
test "$(letters '')$(letters 'not ')" = 00
mv /lab/vault /lab/vault-away
vault Failed
test "$(letters 'not ')" = 1
grep -q 'the recovery vault was not updated: restic .* failed (exit status' /lab/log
if grep -E 'vault.key|/lab/vault' /lab/captured;then exit 1;fi
stop;start
vault Failed
test "$(letters 'not ')" = 1
mv /lab/vault-away /lab/vault
vault Completed
test "$(letters '')$(letters 'not ')" = 11
vault Completed
test "$(letters '')" = 1
# A disk that cannot save the status must not hide the failure on the page.
mv /var/lib/thebackup/vault-schedule.json /lab/schedule
mkdir /var/lib/thebackup/vault-schedule.json
sleep 1
stop;start
for n in $(seq 40);do if [[ $(letters 'not ') = 2 ]];then break;fi;sleep .25;done
test "$(letters 'not ')" = 2
rmdir /var/lib/thebackup/vault-schedule.json
mv /lab/schedule /var/lib/thebackup/vault-schedule.json
[[ $(ctl root '{"Action":"vaultStatus"}') = *'"Status":"Failed"'* ]]
stop;start
for n in $(seq 40);do if [[ $(letters '') = 2 ]];then break;fi;sleep .25;done
test "$(letters '')$(letters 'not ')" = 22
[[ $(ctl root '{"Action":"vaultStatus"}') = *'"Status":"Completed"'* ]]
echo 'PASS: one message when the recovery vault stops, one when it works again, and the reason in the log'
count=$(wc -c </lab/captured)
# Corrupt only the synthetic alert journal. Backups must still work
# without replaying mail or replacing the operator's recovery evidence.
stop
printf 'invalid journal\n' >/var/lib/thebackup/monitor-state
start
view|perl -MJSON::PP -0777 -ne 'die unless decode_json($_)->{Monitoring}{Unavailable}'
deny ctl root "$mail"
backup bob ""
settle
grep -qx 'invalid journal' /var/lib/thebackup/monitor-state
test "$(wc -c </lab/captured)" = "$count"
echo 'PASS: broken monitor history paused delivery without blocking the backup queue'
