#!/bin/bash
# Called in two different containers. Only the isolated repositories and
# the separately mounted vault key survive the loss of the source host.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup /srv/reports
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
umask 077
vault(){ thebackup vault "$1" /storage/vault /separate/vault.key "${@:2}"; }
deny(){ if "$@" >/dev/null 2>&1;then echo "unexpected operation accepted";exit 1;fi; }
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
storage_mode(){
 local revision
 revision=$(ctl root '{"Action":"storage"}'|perl -MJSON::PP -0777 -ne 'my ($p)=grep {$_->{Name} eq "archive"} @{decode_json($_)->{Storage}{Profiles}};print $p->{Version}')
 ctl root "$(printf '{"Action":"saveStorage","Approval":"%s","Profile":{"Name":"archive","Mode":"%s","Connections":3,"DiskLimit":98}}' "$revision" "$1")" >/dev/null
}
start_queue(){
 thebackup serve &
 pid=$!
 for i in $(seq 100); do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
stop_queue(){ kill "$pid";wait "$pid";unset pid; }
trap 'if [[ -n ${pid:-} ]];then stop_queue;fi' EXIT
waitjob(){
 for n in $(seq 160);do
  status=$(ctl root '{"Action":"status","Account":"alice"}')
  current=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == Completed ]];then return;fi
  if [[ $current != Queued && $current != Running ]];then echo "unexpected $current";exit 1;fi
  sleep .25
 done
 exit 1
}
if [[ $1 = destination ]];then adduser -D filler;fi
for user in alice partner;do
 adduser -D "$user"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$user"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
dest="${!#}/cpmove-alice"
mkdir -p "$dest/homedir/site" "$dest/cp"
cp /var/cpanel/users/alice "$dest/cp/alice"
echo "synthetic file" >"$dest/homedir/site/index.php"
echo "temporary" >"$dest/homedir/site/session.log"
echo run >>/tmp/captures
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct
if [[ $1 = source ]];then
 test ! -f /separate/vault.key
 head -c 36 /dev/urandom | base64 >/separate/vault.key
 thebackup enrol alice /storage/alice --reseller
 thebackup enrol-directory reports /srv/reports /storage/reports
 thebackup add-copy alice remote /storage/secondary
 echo '{"archive":"/storage","cloud":"s3:https://example.invalid/isolated/archives","mirror":"sftp:storage-lab:/isolated"}' >/etc/thebackup/destinations
 echo 'AWS_DEFAULT_REGION=us-east-1' >/etc/thebackup/alice.env
 start_queue
 for label in cloud mirror; do
  revision=$(ctl root '{"Action":"storage"}'|LABEL="$label" perl -MJSON::PP -0777 -ne 'my ($p)=grep {$_->{Name} eq $ENV{LABEL}} @{decode_json($_)->{Storage}{Profiles}};print $p->{Version}')
  if [[ $label = mirror ]];then field='"DiskLimit":83';else field='"BudgetMiB":8192,"LockDays":17';fi
  ctl root "$(printf '{"Action":"saveStorage","Approval":"%s","Confirmation":"LOCK cloud 17","Profile":{"Name":"%s","Mode":"active",%s}}' "$revision" "$label" "$field")" >/dev/null
 done
 ctl root '{"Action":"policy","Account":"alice","Format":"tar.gz"}' >/dev/null
 ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
 waitjob
 point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
 ctl root "$(printf '{"Action":"annotate","Account":"alice","ID":"%s","PinDays":45,"Annotation":{"Pinned":true,"Note":"keep for audit"}}' "$point")" >/dev/null
 activity=$(ctl root '{"Action":"previewActivityRetention","Activity":{"LogDays":30,"AlertDays":60,"QueueHours":12}}'|perl -MJSON::PP -0777 -ne 'my $a=decode_json($_)->{Activity};print encode_json({Action=>"saveActivityRetention",Activity=>$a->{Policy},Approval=>$a->{Approval}})')
 ctl root "$activity" >/dev/null
 ctl root '{"Action":"policy","Account":"alice","OnDemand":true,"Monitor":{"GapMinutes":2880},"Format":"tar.gz","DatabaseRecovery":true,"PostgresRecovery":true,"MySQLReplace":true,"PostgresReplace":true,"MySQLUsers":true,"PostgresUsers":true,"OriginalRestore":true,"MailRecovery":true,"MailboxRecovery":true,"MailboxRestrictions":true,"ForwardRecovery":true,"DomainForwardRecovery":true,"MailRules":{"Defaults":true,"Global":true,"Mailbox":true},"Retention":{"Last":2},"AlertEmail":"ops@example.invalid"}' >/dev/null
 # Midnight must not pass during the test, so use a place where it is about noon.
 zone=$(printf 'Etc/GMT%+d' $((10#$(date -u +%H)-12)))
 ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Website","Monitor":{"RunMinutes":75,"WaitMinutes":15},"Scope":{"Format":"tar","Parts":["home"],"Exclude":["**/*.log"]},"Times":[{"At":"00:00","Calendar":{"Zone":"'"$zone"'"}}],"Retention":{"Last":2}}}' >/dev/null
 for n in $(seq 160);do
  if [[ -e /tmp/captures && $(wc -l </tmp/captures) = 2 ]]; then break;fi
  sleep .25
 done
 waitjob
 test "$(wc -l </tmp/captures)" = 2
 ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Databases","LockDays":18,"Disabled":true,"Scope":{"Parts":["mysql","postgres"],"MySQL":{"Mode":"only","Names":["alice_shop"],"MaxMiB":1024},"Postgres":{"Mode":"except","Names":["alice_logs"]}}}}' >/dev/null
 ctl root '{"Action":"accountTags","Account":"alice","Tags":["priority"]}' >/dev/null
 ref=$(ctl root '{"Action":"saveAccountFilter","SavedFilter":{"Name":"Priority accounts","Filter":{"Status":"active","Rows":[[{"Field":"tag","Values":["priority"]}]]}}}' | perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Filters}[0];print encode_json({Field=>"saved",Version=>$d->{Version},Values=>[$d->{ID}]});')
 ctl root "$(printf '{"Action":"saveGroup","Group":{"Filter":{"Status":"active","Rows":[[%s]]},"Plan":{"Name":"Shared web","LockDays":9,"Scope":{"Parts":["home"]}}}}' "$ref")" >/dev/null
 ctl root '{"Action":"saveCondition","Condition":{"Text":"Verify recovery from the intended host."}}' >/dev/null
 ctl root '{"Action":"saveMonitorDelivery","Delivery":{"Email":"recovery@example.invalid","Frequency":"daily","HourUTC":8}}' >/dev/null
 source /tests/hook-lab.sh
 add "After backup" record backup after
 storage_mode readonly
 ctl root '{"Action":"saveResellerDefaults","Rules":{"download":"never"}}' >/dev/null
 grant=$(ctl root '{"Action":"resellerPermissions","Account":"alice"}'|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Reseller}{Approval}')
 ctl root "$(printf '{"Action":"saveReseller","Account":"alice","Target":"partner","Approval":"%s","Rules":{"mysqlRestore":"allow","mysqlUsers":"allow"}}' "$grant")" >/dev/null
 ctl root '{"Action":"savePrivacy","Notices":{"Policy":"Provider privacy notice."}}' >/dev/null
 receipt=$(ctl alice '{"Action":"privacy"}'|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Privacy}{Approval}')
 ctl alice "$(printf '{"Action":"acceptPrivacy","Approval":"%s","AcknowledgePolicy":true}' "$receipt")" >/dev/null
 vault init
 deny thebackup vault backup /storage/vault /etc/thebackup/alice.json
 head -c 36 /dev/urandom | base64 >/root/reused.key
 ln /root/reused.key /etc/thebackup/hard-link
 deny thebackup vault backup /storage/vault /root/reused.key
 rm /etc/thebackup/hard-link
 # A setting that is being saved delays the vault, an interrupted vault backup
 # leaves nothing behind, and nobody waits while the vault uploads.
 mkdir -m 700 /etc/thebackup/.vault-view-old
 ln /etc/thebackup/alice.json /etc/thebackup/.vault-view-old/alice.json
 mv /usr/local/thebackup/restic /usr/local/thebackup/engine
 printf '#!/bin/sh\nif [ "$1" = backup ] && flock -n /var/lib/thebackup/enrol.lock true;then touch /tmp/not-blocked;fi\nexec /usr/local/thebackup/engine "$@"\n' >/usr/local/thebackup/restic
 chmod 700 /usr/local/thebackup/restic
 thebackup vault init /tmp/other-vault /separate/vault.key
 flock /var/lib/thebackup/enrol.lock sleep 3 &
 sleep 1
 thebackup vault backup /tmp/other-vault /separate/vault.key
 test -e /tmp/not-blocked
 test ! -e /etc/thebackup/.vault-view-old
 mv /usr/local/thebackup/engine /usr/local/thebackup/restic
 echo 'PASS: a vault backup waits for a setting and blocks none while it uploads'
 vault schedule off
 deny ctl alice '{"Action":"vaultStatus"}'
 deny ctl partner '{"Action":"vaultBackup"}'
 deny ctl root '{"Action":"vaultSchedule","Schedule":"25:02"}'
 # The vault always uses UTC. The hour that has begun comes again in a day.
 ctl root "{\"Action\":\"vaultSchedule\",\"Schedule\":\"$(date -u +%H:00)\"}" >/dev/null
 for n in $(seq 200);do
  result=$(thebackup vault status)
  if [[ $result = *Completed* ]];then break;fi
  if [[ $result = *Failed* ]];then echo "scheduled vault failed";exit 1;fi
  sleep .25
 done
 [[ $result = *Completed* && $result != */storage/* && $result != */separate/* ]]
 ctl root '{"Action":"vaultSchedule","Schedule":""}' >/dev/null
 stop_queue
 start_queue
 latest=$(vault points | perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{ID}')
 vault inspect "$latest" | perl -MJSON::PP -0777 -ne '
 my ($a)=grep {$_->{Name} eq "alice"} @{decode_json($_)->{Accounts}};
 my %r=map {$_=>1} @{$a->{ResellerRights}};
 die unless $a->{ResellerRetained} && $a->{ResellerName} eq "partner" && $r{mysqlRestore} && $r{mysqlUsers} && !$r{download};'
 test "$(vault points | perl -MJSON::PP -0777 -ne 'print scalar @{decode_json($_)}')" = 1
 echo 'PASS: scheduled encrypted vault, private status and no duplicate on restart'
 test -z "$(find /etc/thebackup -name '.vault-view-*' -print -quit)"
 echo 'PASS: source captured encrypted repository keys, named schedule, exclusions, permissions and protection'
 exit
fi
test "$1" = destination
test ! -e /tmp/captures
test -z "$(ls -A /etc/thebackup)"
point=$(vault points | perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{ID}')
test "${#point}" = 64
head -c 36 /dev/urandom | base64 > /root/wrong.key
deny thebackup vault inspect /storage/vault /root/wrong.key "$point"
vault inspect "$point" >/tmp/report
grep -q '"Protected":1' /tmp/report
grep -q '"Plans":2' /tmp/report
grep -q 'PostgreSQL users' /tmp/report
grep -q 'MySQL / MariaDB users' /tmp/report
grep -q 'Replace MySQL / MariaDB databases' /tmp/report
grep -q 'Replace PostgreSQL databases' /tmp/report
grep -q 'Mailbox settings' /tmp/report
grep -q 'Mailbox restrictions' /tmp/report
grep -q 'Address forwarders' /tmp/report
grep -q 'Domain forwarders' /tmp/report
grep -q 'Default addresses' /tmp/report
grep -q 'Global email filters' /tmp/report
grep -q 'Mailbox filters' /tmp/report
grep -q 'MySQL / MariaDB' /tmp/report
grep -q '"IdentityChanged":true' /tmp/report
if grep -E 'keep for audit|ops@example|AWS_|/storage/alice|alice_shop|alice_logs' /tmp/report;then exit 1;fi
test -z "$(ls -A /etc/thebackup)"
deny vault import "$point"
touch /etc/thebackup/existing
deny vault import "$point" --confirm-empty-host
test -e /etc/thebackup/existing
rm /etc/thebackup/existing
start_queue
deny vault import "$point" --confirm-empty-host
stop_queue
touch /var/lib/thebackup/vault-schedule.json
if vault import "$point" --confirm-empty-host 2>/tmp/refused;then exit 1;fi
grep -q 'remove /var/lib/thebackup/vault-schedule.json' /tmp/refused
rm /var/lib/thebackup/vault-schedule.json
vault import "$point" --confirm-empty-host >/tmp/import
deny vault import "$point" --confirm-empty-host
test "$(stat -c '%U:%a' /etc/thebackup)" = root:700
test "$(stat -c '%U:%a' /etc/thebackup/alice.json)" = root:600
grep -q us-east-1 /etc/thebackup/alice.env
test "$(stat -c '%U:%a' /etc/thebackup/restore-conditions)" = root:600
test "$(stat -c '%U:%a' /etc/thebackup/privacy-notices)" = root:600
test -e /etc/thebackup/destinations
test "$(stat -c '%U:%a' /etc/thebackup/storage-policies)" = root:600
test ! -e /var/lib/thebackup/vault-schedule.json
test -z "$(find /var/lib/thebackup -name state.json -print -quit)"
echo 'PASS: read-only inspection, wrong key and unsafe import rejection, fresh-host installation'
start_queue
deny ctl alice '{"Action":"list"}'
deny ctl partner '{"Action":"list"}'
deny ctl root '{"Action":"backup","Account":"alice"}'
deny ctl root '{"Action":"policy","Account":"alice","Schedule":"00:00"}'
deny ctl root '{"Action":"batchBackup","Targets":["alice"]}'
ctl root '{"Action":"status","Account":"alice"}' | grep -q '"Recovery":'
deny thebackup recovery activate alice --confirm-rebind invalid
test ! -e /tmp/captures
stop_queue
first=$(thebackup points alice remote | perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{ID}')
savedArchive=$(thebackup archive alice "$first" remote)
test "$(basename "$savedArchive")" = partial-alice.tar
copy=$(thebackup recover alice "$first" remote)
grep -qx 'synthetic file' "$copy/homedir/site/index.php"
test ! -e "$copy/homedir/site/session.log"
directory_approval=$(thebackup recovery status | perl -MJSON::PP -0777 -ne 'for (@{decode_json($_)}){ print $_->{Approval} if $_->{Name} eq "reports" }')
test "${#directory_approval}" = 24
thebackup recovery activate reports --confirm-resume "$directory_approval"
deny thebackup recovery activate reports --confirm-resume "$directory_approval"
echo 'PASS: CLI activated a trusted directory enrolled before its first backup'
get_approval(){ thebackup recovery status | perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{Approval}'; }
approval=$(get_approval)
test "${#approval}" = 24
deny thebackup recovery activate alice --confirm-resume "$approval"
sed -i s/123/124/ /var/cpanel/users/alice
deny thebackup recovery activate alice --confirm-rebind "$approval"
approval=$(get_approval)
mv /storage/alice /storage/primary-unavailable
deny thebackup recovery activate alice --confirm-rebind "$approval"
deny thebackup recovery rebuild alice bogus --confirm-new-primary
thebackup recovery rebuild alice remote --confirm-new-primary
deny thebackup recovery rebuild alice remote --confirm-new-primary
rebuilt=$(thebackup points alice | perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{ID}')
rebuiltArchive=$(thebackup archive alice "$rebuilt")
cmp "$savedArchive" "$rebuiltArchive"
# The rebuilt primary keeps the choice of the original, open without a key.
RESTIC_CACHE_DIR=/tmp/open-cache restic -r "$(ls -d /var/lib/thebackup/repositories/rebuilt-alice-*)" --insecure-no-password --no-lock snapshots --json|grep -q "$rebuilt"
echo 'PASS: archive remained byte-identical across independent keys and a rebuilt primary'
copy=$(thebackup recover alice "$rebuilt")
grep -qx 'synthetic file' "$copy/homedir/site/index.php"
test ! -e "$copy/homedir/site/session.log"
deny thebackup recovery activate alice --confirm-rebind "$approval"
approval=$(get_approval)
test ! -e /storage/alice
# No account remains on the replacement host. Exercise creation from the
# read-only mirror using the recovered key, conditions and repository ID.
mv /home/alice /tmp/previous-home
mv /var/cpanel/users/alice /tmp/previous-metadata
sed -i 's/^alice:/previous:/' /etc/passwd /etc/group /etc/shadow
cat >/usr/local/cpanel/scripts/restorepkg <<'SCRIPT'
#!/bin/bash
set -eu
test -e /.dockerenv && test "$#" = 2 && test "$1" = --restricted
test ! -e /var/cpanel/users/alice && test ! -e /home/alice
test "$(basename "$2")" = cpmove-alice.tar.gz
mkdir -m 700 /tmp/stage
tar -xzf "$2" -C /tmp/stage
src=/tmp/stage/cpmove-alice
grep -qx 'synthetic file' "$src/homedir/site/index.php"
adduser -D -u 19439 alice
cp -R "$src/homedir/." /home/alice/
chown -R alice:alice /home/alice
sed 's/STARTDATE=123/STARTDATE=555/' "$src/cp/alice" >/var/cpanel/users/alice
SCRIPT
chmod 755 /usr/local/cpanel/scripts/restorepkg
start_queue
create=$(ctl root '{"Action":"accountPoints","Account":"alice","Target":"remote"}'|perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{AccountPoints};
 die unless $d->{Skipped}==1 && @{$d->{Points}}==1;
 my $p=$d->{Points}[0];
 print encode_json({Action=>"restoreMissing",Account=>"alice",Confirmation=>"alice",Target=>"remote",ID=>$p->{ID},Approval=>$p->{Approval}});')
if ctl root "$create" >/tmp/terms 2>/tmp/challenge;then exit 1;fi
grep -q '^428 ' /tmp/challenge
reviewed=$(CREATE="$create" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);my $q=decode_json($ENV{CREATE});
 die unless $d->{Items}[0]{Text} eq "Verify recovery from the intended host.";
 $q->{Acceptance}={Ticket=>$d->{Ticket},Accepted=>[$d->{Items}[0]{ID}]};print encode_json($q);' /tmp/terms)
ctl root "$reviewed" >/dev/null
for i in $(seq 300);do
 report=$(ctl root '{"Action":"status","Account":"alice"}')
 state=$(printf %s "$report"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Recovery}{LastCreation}{State}')
 if [[ "$state" = Review ]];then break;fi
 if [[ "$state" != Queued && "$state" != Running ]];then echo "Unexpected creation state $state";exit 1;fi
 sleep .25
done
test "$state" = Review
grep -qx 'synthetic file' /home/alice/site/index.php
test "$(stat -c %U /home/alice/site/index.php)" = alice
deny ctl alice '{"Action":"list"}'
deny ctl root "$(printf '{"Action":"activateRecovery","Account":"alice","ID":"alice","Rebind":true,"Approval":"%s"}' "$approval")"
activation=$(printf %s "$report"|perl -MJSON::PP -0777 -ne '
 my $r=decode_json($_)->{Recovery};
 die unless $r->{IdentityChanged} && $r->{CurrentUID}==19439;
 print encode_json({Action=>"activateRecovery",Account=>"alice",ID=>"alice",Rebind=>JSON::PP::true,Approval=>$r->{Approval},Reviewed=>$r->{LastCreation}{ID}});')
echo 'PASS: replacement host recreated the missing account from a verified read-only secondary while the primary was offline'
deny ctl alice "$activation"
deny ctl root '{"Action":"activateRecovery","Account":"alice","ID":"alice","Rebind":true,"Approval":"wrong"}'
ctl root "$activation" >/dev/null
deny ctl root "$activation"
deny ctl partner '{"Action":"list"}'
ctl root '{"Action":"resellerPermissions","Account":"alice"}' | perl -MJSON::PP -0777 -ne '
 my $v=decode_json($_)->{Reseller};
 die if $v->{Active} || $v->{GrantedTo} || $v->{Overrides} || $v->{Effective}{mysqlRestore} || $v->{Effective}{mysqlUsers};
 die unless $v->{Defaults}{download} eq "never" && !$v->{Effective}{download};'
echo 'PASS: recovered reseller defaults retained, prior identity and exceptions dropped after rebind'
ctl root '{"Action":"storage"}' |perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Storage};
 my ($p)=grep {$_->{Name} eq "archive"} @{$d->{Profiles}};
 my ($s3)=grep {$_->{Name} eq "cloud"} @{$d->{Profiles}};
 my ($ssh)=grep {$_->{Name} eq "mirror"} @{$d->{Profiles}};
 die unless  $s3->{Limits}{BudgetMiB}==8192 && $s3->{Limits}{LockDays}==17 && $ssh->{Limits}{DiskLimit}==83 && !$ssh->{Usage};
 die unless $p->{Mode} eq "readonly" && !$p->{Available} && $p->{DiskLimit}==98 && $p->{Connections}==3;'
echo 'PASS: remote storage budgets and SFTP thresholds restored without contacting providers'
for label in "" remote;do
 ctl root "$(printf '{"Action":"checkStorage","Account":"alice","Target":"%s"}' "$label")" | grep -q '"Pinned":true'
done
storage_mode active
ctl root '{"Action":"monitoring"}' |perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Monitoring};
 die unless $d->{Delivery}{Email} eq "recovery\@example.invalid" && !$d->{Delivery}{Frequency};
 die unless @{$d->{Rows}}==2 && !$d->{Critical} && !$d->{Last}{Status};
 die unless grep {$_->{Monitor}{WaitMinutes}==15 && $_->{Monitor}{RunMinutes}==75} @{$d->{Rows}};
 die unless grep {$_->{Monitor}{GapMinutes}==2880} @{$d->{Rows}};
'
echo 'PASS: monitor thresholds recovered with fresh history and email delivery disabled'
ctl root '{"Action":"activityRetention"}' |perl -MJSON::PP -0777 -ne '
 my $p=decode_json($_)->{Activity}{Policy};
 die unless $p->{Paused} && $p->{LogDays}==30 && $p->{AlertDays}==60 && $p->{QueueHours}==12'
echo 'PASS: activity and alert retention restored paused on the replacement host'
ctl root '{"Action":"hooks"}' | perl -MJSON::PP -0777 -ne '
 my $v=decode_json($_)->{Hooks};
 die unless @{$v->{Items}}==1 && $v->{Items}[0]{Disabled} && $v->{Items}[0]{Name} eq "After backup" && !keys %{$v->{Programs}};'
test ! -e /usr/local/libexec/thebackup-hooks/record
echo 'PASS: hooks restored disabled and the source program was not imported'
test -z "$(find /var/lib/thebackup -name 'privacy-*' -print -quit)"
deny ctl alice '{"Action":"list"}'
receipt=$(ctl alice '{"Action":"privacy"}' |perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Privacy};
 die if $d->{AcceptedAt} || $d->{Policy} ne "Provider privacy notice.";
 print $d->{Approval};')
ctl alice "$(printf '{"Action":"acceptPrivacy","Approval":"%s","AcknowledgePolicy":true}' "$receipt")" >/dev/null
echo 'PASS: provider notices restored while the replacement host required fresh acknowledgement'
ctl root '{"Action":"restoreConditions"}' |grep -q 'Verify recovery from the intended host.'
if ctl alice "$(printf '{"Action":"copy","Account":"alice","ID":"%s","Path":"homedir"}' "$rebuilt")" >/tmp/review 2>/tmp/challenge;then exit 1;fi
grep -q '^428 ' /tmp/challenge
grep -q 'Verify recovery from the intended host.' /tmp/review
echo 'PASS: provider conditions restored from the encrypted vault and enforced immediately after reactivation'
echo 'PASS: read-only mirror rebuilt without changing its policy, both repository identities verified'
status=$(ctl root '{"Action":"status","Account":"alice"}')
printf %s "$status" | perl -MJSON::PP -0777 -ne '
 my $s=decode_json($_)->{State};
 die unless $s->{ExpiryHold} && $s->{Retention}{Last}==2 && $s->{DatabaseRecovery} && $s->{MySQLReplace} && $s->{PostgresReplace} && $s->{MySQLUsers} && $s->{PostgresUsers} && $s->{OriginalRestore} && $s->{MailRecovery} && $s->{MailboxRecovery} && $s->{MailboxRestrictions} && $s->{MailRules}{Defaults} && $s->{MailRules}{Global} && $s->{MailRules}{Mailbox} && $s->{OnDemand};
 die unless $s->{ForwardRecovery} && $s->{DomainForwardRecovery};
 die unless $s->{Format} eq "tar.gz" && $s->{Plans}[0]{Scope}{Format} eq "tar" && $s->{Points}[1]{Archive}{Format} eq "tar.gz";
 my $db=$s->{Plans}[1];
 die unless $s->{PostgresRecovery} && $db->{Disabled} && $db->{LockDays}==18 && $db->{Name} eq "Databases";
 my ($sql,$pg)=@{$db->{Scope}}{qw(MySQL Postgres)};
 die unless $sql->{Mode} eq "only" && $sql->{Names}[0] eq "alice_shop" && $sql->{MaxMiB}==1024;
 die unless $pg->{Mode} eq "except" && $pg->{Names}[0] eq "alice_logs";
 die unless @{$s->{Points}}==2 && !$s->{Jobs} && $s->{Plans}[0]{Name} eq "Website" && $s->{Plans}[0]{Times}[0]{Last};
 die unless grep {$_->{Pinned} && $_->{Until} && $_->{Note} eq "keep for audit"} values %{$s->{Notes}};
'
ctl root '{"Action":"groupJobs"}' | perl -MJSON::PP -0777 -ne '
 my $book=decode_json($_);my $g=$book->{Groups}[0];my $f=$book->{Filters}[0];
 die unless $g->{Plan}{Disabled} && $g->{Plan}{LockDays}==9 && $g->{Plan}{Name} eq "Shared web" && !$g->{Report};
 die unless $f->{Name} eq "Priority accounts" && $f->{UsedBy}[0] eq "Shared web" && $f->{Filter}{Rows}[0][0]{Values}[0] eq "priority";
 my $link=$g->{Filter}{Rows}[0][0];die unless $link->{Field} eq "saved" && $link->{Values}[0] eq $f->{ID} && $link->{Version} eq $f->{Version};'
printf %s "$status" | perl -MJSON::PP -0777 -ne 'die unless decode_json($_)->{State}{Tags}[0] eq "priority"'
deny ctl alice '{"Action":"groupJobs"}'
echo 'PASS: reusable filters, shared rules and private tags recovered with all group jobs paused'
echo 'PASS: mail routing and database permissions, paused selections, name rules and size limit restored across hosts'
test ! -e /tmp/captures
ctl alice '{"Action":"list"}' | grep -q '"Count":2'
for n in 1 2 3;do
 ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
 waitjob
done
printf %s "$status" | perl -MJSON::PP -0777 -ne 'die unless @{decode_json($_)->{State}{Points}}==5'
stop_queue
start_queue
ctl root '{"Action":"status","Account":"alice"}' | grep -q '"ExpiryHold":true'
deny ctl alice '{"Action":"resumeExpiry","Account":"alice","ID":"alice"}'
deny ctl root '{"Action":"resumeExpiry","Account":"alice","ID":"bob"}'
ctl root '{"Action":"resumeExpiry","Account":"alice","ID":"alice"}' >/dev/null
deny ctl root '{"Action":"resumeExpiry","Account":"alice","ID":"alice"}'
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob
printf %s "$status" | perl -MJSON::PP -0777 -ne '
 my $s=decode_json($_)->{State};
 die if $s->{ExpiryHold};
 die unless @{$s->{Points}}==4;
 my ($protected)=keys %{$s->{Notes}};
 die unless grep {$_->{ID} eq $protected && $_->{Account}} @{$s->{Points}};
'
test ! -e /storage/alice
echo 'PASS: the original repository remained offline after a verified rebuild'
echo 'PASS: expiry stayed paused across backup and restart, then honoured the recovered pin'
echo 'PASS: held access, mirror restore, changed UID binding, stale review rejection, catalogue, pins, no replay and separate expiry release'
