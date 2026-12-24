#!/bin/bash
# Called only by the synthetic history fixture, never on a panel server.
set -Eeuo pipefail
test -e /.dockerenv && test -f /lab/server.log
age 60 obsolete
old=$(histories root|field Histories.Entries.0.ID)
before=$(snapshot_hash)
query=$(preview "$old" 30)
mv /var/cpanel/users/alice /lab/former-user
sed -i 's/^alice:/retired:/' /etc/passwd /etc/group /etc/shadow
deny ctl root "$query"
mv /home/alice /lab/former
test "$(histories root|field Histories.Entries.0.CanExpire)" = 1
if [[ $1 = orphan-sftp ]];then
 for mode in readonly disabled active;do
  revision=$(ctl root '{"Action":"storage"}'|perl -MJSON::PP -0777 -ne 'my ($p)=grep {$_->{Name} eq "remote"} @{decode_json($_)->{Storage}{Profiles}};print $p->{Version}')
  ctl root "$(printf '{"Action":"saveStorage","Approval":"%s","Profile":{"Name":"remote","Mode":"%s","Connections":2}}' "$revision" "$mode")" >/dev/null
  if [[ $mode != active ]];then
   deny ctl root "$query"
   test "$(snapshot_hash)" = "$before"
  fi
 done
 echo 'PASS: read-only and disabled SFTP mirror each blocked removal from all destinations'
fi
request=$(authorize "$query")
limits true
ctl root "$request" >/dev/null
test "$(rules|field OrphanRules.0.State)" = Scheduled
# If even the old home directory returns, the absence check fails.
mv /lab/former /home/alice
limits false
waitstate Blocked
test ! -e /lab/forgot
test "$(snapshot_hash)" = "$before"
echo 'PASS: incomplete termination could not enable expiry, returned home blocked queued removal from both stores'
mv /home/alice /lab/former
rev=$(rules|field OrphanRules.0.Revision)
req=$(authorize "$(preview "$old" 30 "$rev")")
limits true
ctl root "$req" >/dev/null
touch /lab/stop
limits false
for i in $(seq 500);do if test -f /lab/checking;then break;fi;sleep .1;done
test -f /lab/checking
mv /lab/former-user /var/cpanel/users/alice
rm /lab/stop
waitstate Blocked
test ! -e /lab/forgot
test "$(snapshot_hash)" = "$before"
echo 'PASS: cPanel metadata returning during the integrity check stopped the first write'
mv /var/cpanel/users/alice /lab/former-user
rev=$(rules|field OrphanRules.0.Revision)
ctl root "$(authorize "$(preview "$old" 30 "$rev")")" >/dev/null
waitstate Complete
test "$(rules|field OrphanRules.0.Removed)" = 2
test "$(wc -l </lab/forgot)" = 2
test "$(histories root|field Histories.Entries.0.Count)" = 0
test "$(grep -c '^1$' /lab/forgot)" = 2
if [[ $1 = orphan-sftp ]];then test -f /lab/sftp-option;fi
for label in "" mirror;do
 listing=$(ctl root "$(source_request historyPoints 101 "$label")")
 if [[ $listing == *HistoryPoints* ]];then exit 1;fi
done
stop;start
test "$(rules|field OrphanRules.0.State)" = Complete
test "$(cat /home/bob/untouched)" = sibling
test "$(wc -l </lab/forgot)" = 2
echo 'PASS: last eligible backup removed after fresh review, both empty repositories verified and completion survived restart'
