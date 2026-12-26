#!/bin/bash
# Backups of accounts that cPanel no longer has. They stay without a rule. With
# one they go after an email and a full week, on every storage place. "changes"
# covers what can change in between: names, administrators and files.
set -Eeuo pipefail
test -e /.dockerenv && test ! -e /usr/local/cpanel || exit 1
mkdir -p /usr/local/thebackup /usr/local/cpanel/{scripts,bin,whostmgr/addonfeatures} /run/thebackup /var/cpanel/{users,suspended} /storage /lab
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cat >/usr/local/thebackup/restic <<'WRAP'
#!/bin/bash
touch /lab/used
if [[ $1 = forget ]];then
 echo "$RESTIC_REPOSITORY" >>/lab/forgot
 touch /lab/forgetting
 while test -e /lab/wait;do sleep .1;done
fi
if [[ $1 = snapshots && -e /lab/hold ]];then
 touch /lab/reading
 while test -e /lab/hold;do sleep .1;done
fi
exec /restic "$@"
WRAP
chmod 755 /usr/local/thebackup/restic
rm -f /usr/sbin/sendmail
cat >/usr/sbin/sendmail <<'MAIL'
#!/bin/sh
test ! -e /lab/no-mail || { echo 'mail is off for this test' >&2;exit 1; }
cat >>/lab/mail
echo ===== >>/lab/mail
MAIL
chmod 755 /usr/sbin/sendmail
: >/lab/mail
echo 'CONTACTEMAIL root, admin@example.test' >/etc/wwwacct.conf
export PATH=/usr/local/thebackup:$PATH
account(){
 adduser -D "$1"
 echo "site of $1" >"/home/$1/index.html"
 printf 'USER=%s\nDNS=%s.example.test\nSTARTDATE=%s\nOWNER=root\n' "$1" "$1" "$2" >"/var/cpanel/users/$1"
}
made=123
for u in alice bob carol dave;do account "$u" $((made++));done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
name="${@: -2:1}" dest="${!#}/cpmove-${@: -2:1}"
echo "$name" >>/tmp/captures
while test -e "/tmp/slow-$name";do sleep .1;done
mkdir -p "$dest"/{homedir,cp}
cp -a "/home/$name/." "$dest/homedir/"
cp "/var/cpanel/users/$name" "$dest/cp/$name"
SCRIPT
cat >/usr/local/cpanel/bin/whmapi1 <<'SCRIPT'
#!/bin/sh
case "$2 $4" in
 'add_override_features_for_user features={"thebackup":"1"}'|'remove_override_features_for_user features=["thebackup"]')
  file=/var/cpanel/users/${3#user=}
  sed -i '/^FEATURE-THEBACKUP=/d' "$file"
  case $2 in add*) echo FEATURE-THEBACKUP=1 >>"$file";;esac
  echo "$2 $3" >>/tmp/icon-log
  echo '{"metadata":{"result":1,"reason":"OK"}}'
  exit;;
esac
test "$*" = "--output=json get_disk_usage" || exit 1
echo '{"metadata":{"result":1,"reason":"OK"},"data":{"accounts":[{"user":"alice","blocks_used":2048},{"user":"bob","blocks_used":"4096"},{"user":"carol","blocks_used":null}]}}'
SCRIPT
chmod 755 /usr/local/cpanel/scripts/pkgacct /usr/local/cpanel/bin/whmapi1
start(){
 rm -f /run/thebackup/panel.sock
 thebackup serve 2>>/tmp/service.log &
 pid=$!
 for i in $(seq 100);do if test -S /run/thebackup/panel.sock;then break;fi;sleep .1;done
}
stop(){ kill "${1:--TERM}" "$pid";wait "$pid"||:; }
trap 'echo "failed at line $LINENO: $BASH_COMMAND"' ERR
trap 'code=$?;kill "$pid" 2>/dev/null||:;if test "$code" != 0;then tail -n 12 /tmp/service.log;fi' EXIT
ctl(){ printf '%s' "$1"|thebackup ctl >/tmp/reply||{ cat /tmp/reply >&2;return 1; };cat /tmp/reply; }
refuse(){ if ctl "$2" >/tmp/out 2>&1;then echo "unexpected success ${BASH_LINENO[0]}";exit 1;fi;grep -q "$1" /tmp/out||{ cat /tmp/out;exit 1; }; }
field(){ perl -MJSON::PP -0777 -ne "my \$d=decode_json(\$_);my \$v=$1;print \$v//''"; }
job(){ ctl "{\"Action\":\"status\",\"Account\":\"$1\"}"|field '$d->{State}{Jobs}[0]{State}'; }
finish(){
 for i in $(seq 240);do
  now=$(job "$1")
  if [[ $now = "${2:-Completed}" ]];then return;fi
  [[ $now = Queued || $now = Running ]]||{ echo "job $now";exit 1; }
  sleep .2
 done
 exit 1
}
view(){ ctl '{"Action":"deletedAccounts"}'; }
gone(){ view|field "do{my (\$a)=grep{\$_->{Name} eq '$1'}@{\$d->{Deleted}{Accounts}};\$a?join '|',map{\$a->{\$_}//''}split(/,/,'$2'):'none'}"; }
# Give the removal, the emails and the list time to follow.
until_is(){ for i in $(seq 400);do now=$(gone "$1" "$2");if [[ $now = $3 ]];then return;fi;sleep .1;done;echo "$1: got '$now', expected '$3'";exit 1; }
delete(){ mkdir -p /lab/former;mv "/var/cpanel/users/$1" "/lab/former/$1.conf";mv "/home/$1" "/lab/former/$1";deluser "$1" 2>/dev/null||:;! id "$1" 2>/dev/null; }
comeback(){ adduser -D -H "$1";mv "/lab/former/$1" "/home/$1";mv "/lab/former/$1.conf" "/var/cpanel/users/$1"; }
# Move the clock of one account back by a number of days, while the service is off.
back(){ ACCOUNT=$1 SINCE=$2 WARNED=${3:-} perl -MJSON::PP -MPOSIX=strftime -0777 -i -ne '
 my $d=decode_json($_);my $a=$d->{Accounts}{$ENV{ACCOUNT}} or die;my $at=sub{strftime("%Y-%m-%dT%H:%M:%SZ",gmtime(time-$_[0]*86400))};
 $a->{Since}=$at->($ENV{SINCE});$a->{Warned}=$at->($ENV{WARNED}) if $ENV{WARNED} ne "";print encode_json($d)' /var/lib/thebackup/deleted-accounts.json;chown root:root /var/lib/thebackup/deleted-accounts.json;chmod 600 /var/lib/thebackup/deleted-accounts.json; }
rule(){ printf '{"Action":"saveDeletedRule","Reviewed":"%s","Deleted":%s%s}' "$(view|field '$d->{Deleted}{Revision}')" "$1" "${2:-}"; }
one(){ printf '{"Action":"%s","Account":"%s","Approval":"%s","Confirmation":"%s"}' "$1" "$2" "$(gone "$2" ID)" "${3:-$2}"; }
snapshots(){ RESTIC_CACHE_DIR=/tmp/c /restic -r "$1" --insecure-no-password snapshots --json|field 'scalar @$d'; }
mails(){ grep -c ===== /lab/mail||:; }
days(){ perl -MTime::Local -e '$ARGV[0]=~/^(\d+)-(\d+)-(\d+)T(\d+):(\d+):(\d+)/ or die;printf "%.0f",(timegm($6,$5,$4,$3,$2-1,$1)-time)/86400' "$1"; }
local=/var/lib/thebackup/repositories
(umask 077;echo '{"cold":"/storage/accounts"}' >/etc/thebackup/destinations)
start
approval=$(ctl '{"Action":"accountChoices"}'|field '$d->{GroupProfiles}{local}')
on(){ printf '{"Action":"switchOn","Account":"%s","Destination":"local","Approval":"%s","Schedule":"%s","Calendar":{"Zone":"Europe/Athens"},"Retention":{"Last":2,"Daily":7}}' "$1" "$approval" "${2:-}"; }
for u in alice bob carol dave;do ctl "$(on "$u")" >/dev/null;done
for u in alice bob carol dave;do finish "$u";done
stop
thebackup add-copy alice mirror /storage/mirror >/dev/null
start
ctl '{"Action":"backup","Account":"alice"}' >/dev/null;finish alice
test "$(snapshots $local/alice)" -ge 2;test "$(snapshots /storage/mirror)" -ge 1
if [[ ${1:-} = changes ]];then
expire='{"Mode":"expire","Days":30,"Email":"boss@example.test"}'
book=/var/lib/thebackup/deleted-accounts.json
begin(){ ctl "$(rule "$expire" ",\"Agree\":true,\"Targets\":[${1:-}]")" >/dev/null; }
due_now(){ stop;back "$1" 400 8;start; }
# A removal starts by reading every copy. Nobody else opens the storage here.
untouched(){ rm -f /lab/used;"$@";sleep 4;test ! -e /lab/used; }
# Wait until the service has noted that an account is gone.
missing(){ delete "$1";stop;start;for i in $(seq 100);do if grep -q "\"$1\"" $book;then return;fi;sleep .1;done;exit 1; }

# The page says that an unreadable rule deletes nothing. A file from a later
# version is one, and it can name accounts whose time is over.
unreadable(){
 missing alice;begin
 stop;back alice 400 8;cp -p $book /lab/book
 perl -pi -e 's/\}\s*$/,"Later":1}/' $book;chmod 600 $book;untouched start
 refuse 'nothing is deleted' '{"Action":"deletedAccounts"}'
 test "$(snapshots $local/alice)" -ge 2;test "$(mails)" = 0
 stop;cp -p /lab/book $book;comeback alice;start
}

# An account that cPanel renamed is not deleted. When its new name already has
# backups of its own, the old ones stay in the list and no rule removes them.
renamed(){
 begin
 sed 's/^USER=.*/USER=karl/' /var/cpanel/users/carol >/var/cpanel/users/karl;rm /var/cpanel/users/carol
 mv /home/carol /home/karl;sed -i 's/^carol:/karl:/;s#/home/carol:#/home/karl:#' /etc/passwd /etc/group /etc/shadow
 stop;thebackup enrol karl /storage/karl >/dev/null
 start;for i in $(seq 100);do if grep -q '"carol"' $book;then break;fi;sleep .1;done
 untouched due_now carol
 until_is carol Issue 'This account has another name*'
 untouched refuse 'another name' "$(one removeDeleted carol)"
 test "$(snapshots $local/carol)" = 1
}

# Two administrators have the list open. One keeps an account.
window(){
 missing bob;begin
 old=$(rule "$expire" ',"Agree":true')
 ctl "$(one keepDeleted bob)" >/dev/null
 refuse 'list of deleted accounts changed' "$old"
 test "$(gone bob Keep)" = 1
 comeback bob;stop;start
}

# One administrator deletes at once. Reading the copies takes long, and
# meanwhile another one keeps the account.
meanwhile(){
 missing dave
 request=$(one removeDeleted dave) keep=$(one keepDeleted dave)
 touch /lab/hold
 (if printf %s "$request"|thebackup ctl >/lab/answer 2>&1;then echo accepted >>/lab/answer;fi) & asked=$!
 for i in $(seq 100);do if test -e /lab/reading;then break;fi;sleep .1;done
 test -e /lab/reading
 ctl "$keep" >/dev/null
 rm /lab/hold;wait $asked
 grep -q 'list of deleted accounts changed' /lab/answer
 untouched true
 test "$(gone dave Keep,Count)" = '1|1';test "$(snapshots $local/dave)" = 1
 comeback dave;stop;start
}

# The email does not wait until slow storage has been read, or its week would
# count from an earlier time and it could go out for a rule that has changed.
prompt(){
 missing alice;missing bob;begin
 stop;back alice 400 8;back bob 400;rm -f /lab/reading;before=$(mails)
 touch /lab/hold;start
 for i in $(seq 100);do if test -e /lab/reading;then break;fi;sleep .1;done
 test -e /lab/reading
 for i in $(seq 20);do if test "$(mails)" -gt "$before";then break;fi;sleep .1;done
 test "$(mails)" = "$((before+1))"
 ctl "$(rule '{"Mode":""}')" >/dev/null
 rm /lab/hold;comeback alice;comeback bob;stop;start
}

# The list of cPanel accounts cannot be read for a while.
away(){
 missing bob
 ctl "$(one keepDeleted bob)" >/dev/null
 stop;back bob 50;mv /var/cpanel/users /var/cpanel/away
 start;sleep 3;stop
 mv /var/cpanel/away /var/cpanel/users;start;sleep 1
 test "$(gone bob Keep)" = 1;test "$(days "$(gone bob Since)")" -eq -50
 # An account that is there again is forgotten all the same.
 comeback bob;stop;start;sleep 1;missing bob
 test "$(gone bob Keep)" = '';test "$(days "$(gone bob Since)")" -eq 0
 comeback bob;stop;start
}

# An earlier failure says nothing about an account that stays.
attention(){
 missing alice;begin
 mv /storage/mirror /storage/away;due_now alice
 until_is alice Issue 'Cannot verify*'
 ctl "$(one keepDeleted alice)" >/dev/null
 test "$(gone alice Keep,Issue)" = '1|'
 ctl "$(rule '{"Mode":""}')" >/dev/null
 test "$(gone alice Keep,Issue)" = '|'
 mv /storage/away /storage/mirror;comeback alice;stop;start
}

# "Keep" also ends a schedule by the age of the backups, but only its own.
schedule(){
 missing bob;missing dave
 rules(){ ctl '{"Action":"orphanRules"}'|field "(grep {\$_->{Account} eq '$1'}@{\$d->{OrphanRules}})[0]{$2}"; }
 aged(){
  ctl "$(printf '{"Action":"previewOrphan","Account":"%s","HistoryID":"%s","OrphanDays":60,"Reviewed":"%s"}' "$1" "$(gone "$1" ID)" "${2:-}")"|perl -MJSON::PP -0777 -ne '
   my $d=decode_json($_)->{Orphan};print encode_json({Action=>"saveOrphan",Account=>$d->{Account},HistoryID=>$d->{ID},Approval=>$d->{Approval},Reviewed=>$d->{Revision},OrphanDays=>$d->{Days},Confirmation=>"EXPIRE $d->{Account} ".substr($d->{ID},0,12)})' >/lab/approval
  ctl "$(cat /lab/approval)" >/dev/null
  test "$(rules "$1" State)" = Scheduled
 }
 aged bob;aged dave
 ctl "$(one keepDeleted bob)" >/dev/null
 test "$(rules bob State) $(rules dave State)" = 'Paused Scheduled'
 ctl "$(one releaseDeleted bob)" >/dev/null
 aged bob "$(rules bob Revision)"
 begin '"bob"'
 test "$(rules bob State) $(rules dave State)" = 'Paused Scheduled'
 comeback bob;comeback dave;stop;start
}

# The backups of an earlier customer with the same name stay. Nothing says that
# they go on a day that has passed.
former(){
 missing alice;account alice 777
 ctl '{"Action":"histories","Account":"alice"}'|perl -MJSON::PP -0777 -ne '
  my $h=decode_json($_)->{Histories};my ($to)=grep {$_->{Name} eq "cold"}@{$h->{Destinations}};
  print encode_json({Action=>"separateHistory",Account=>"alice",ID=>$h->{Entries}[0]{ID},Approval=>$to->{Approval},Confirmation=>"alice",Destination=>"cold"})' >/lab/separate
 ctl "$(cat /lab/separate)" >/dev/null
 ctl '{"Action":"backup","Account":"alice"}' >/dev/null;finish alice
 rm -r /lab/former/alice;missing alice;begin;due_now alice
 until_is alice Count,Removing '0|'
 test "$(snapshots $local/alice)" -ge 2
 test "$(gone alice Due,Issue)" = '|'
}

for scenario in unreadable window meanwhile prompt away attention schedule renamed former;do "$scenario";echo "PASS: $scenario";done
exit
fi
for op in deletedAccounts saveDeletedRule keepDeleted releaseDeleted removeDeleted;do
 if printf '{"Action":"%s","Account":"alice"}' "$op"|su -s /bin/sh alice -c 'thebackup ctl' >/dev/null 2>&1;then exit 1;fi
done
test "$(view|field 'join "|",$d->{Deleted}{Mode},$d->{Deleted}{Suggested},scalar @{$d->{Deleted}{Accounts}}')" = '|admin@example.test|0'

# Without a rule everything stays, and a deleted account has no more jobs.
delete alice
ctl '{"Action":"policy","Account":"alice","Schedule":"00:00","Calendar":{"Zone":"UTC"}}' >/dev/null
before=$(ctl '{"Action":"status","Account":"alice"}'|field 'scalar @{$d->{State}{Jobs}}')
stop;start
until_is alice Count,Due,Keep,Issue '2|||'
back_since(){ stop;back "$@";start; }
back_since alice 400
sleep 1
test "$(gone alice Count,Due)" = '2|';test "$(mails)" = 0;test ! -e /lab/forgot
test "$(ctl '{"Action":"status","Account":"alice"}'|field 'scalar @{$d->{State}{Jobs}}')" = "$before"
test "$(ctl '{"Action":"list"}'|field '$d->{Deleted}{Accounts}[0]{Name}')" = alice
echo 'PASS: without a rule the backups of a deleted account stay'

# Asking sends one email and removes nothing.
refuse 'email address' "$(rule '{"Mode":"ask"}')"
ctl "$(rule '{"Mode":"ask","Email":"boss@example.test"}')" >/dev/null
for i in $(seq 50);do if test "$(mails)" = 1;then break;fi;sleep .1;done
grep -q '^To: boss@example.test' /lab/mail;test "$(grep -c '^alice (alice.example.test)' /lab/mail)" = 2
stop;start;sleep 1
test "$(mails)" = 1;test "$(gone alice Due,Issue)" = '|';test ! -e /lab/forgot
echo 'PASS: asking sends one email and removes nothing'

# A rule needs a clear yes, an address and the list the administrator saw.
expire='{"Mode":"expire","Days":30,"Email":"boss@example.test"}'
refuse 'invalid' "$(rule "$expire")"
refuse 'invalid' "$(rule '{"Mode":"expire","Days":3,"Email":"boss@example.test"}' ',"Agree":true')"
old=$(rule "$expire" ',"Agree":true')
delete bob
refuse 'list of deleted accounts changed' "$old"
# Without a delivered email the week never starts.
touch /lab/no-mail
ctl "$(rule "$expire" ',"Agree":true,"Targets":["bob"]')" >/dev/null
for i in $(seq 50);do if test "$(view|field '$d->{Deleted}{MailFailed}')" = 1;then break;fi;sleep .1;done
test "$(view|field '$d->{Deleted}{MailFailed}')" = 1
test "$(gone alice Warned)" = '';test "$(days "$(gone alice Due)")" = 7
grep -q 'was not sent: exit status 1: mail is off for this test' /tmp/service.log
rm /lab/no-mail
stop;start
until_is alice Warned '20*'
due=$(gone alice Due)
test "$(mails)" = 2;test "$(days "$due")" = 7
test "$(gone bob Keep,Due)" = '1|'
grep -q "^alice (alice.example.test): ${due%%T*}" /lab/mail
# Six days after the email nothing has gone, whatever the age.
back_since alice 400 6;sleep 1
test "$(gone alice Count)" = 2;test ! -e /lab/forgot
echo 'PASS: nothing goes without a delivered email and a full week'

# An account that returns in time keeps everything.
delete carol
until_is carol Count '1' || :
stop;start;until_is carol Count 1
stop;back carol 100 50;comeback carol;start;sleep 1
test "$(gone carol Count)" = none
test "$(snapshots $local/carol)" -ge 1
if grep -q carol /lab/forgot 2>/dev/null;then exit 1;fi
# Its next deletion starts from the beginning.
delete carol;stop;start;until_is carol Warned ''
test "$(days "$(gone carol Due)")" = 30
comeback carol
echo 'PASS: an account that returns keeps its backups and the clock starts again'

# The week is over. A storage place that is away stops the removal on all others.
mv /storage/mirror /storage/away
back_since alice 400 8
until_is alice Issue 'Cannot verify*'
test ! -e /lab/forgot;test "$(snapshots $local/alice)" -ge 2
mv /storage/away /storage/mirror
# The service dies in the middle of the removal and finishes it later.
touch /lab/wait
stop;start
for i in $(seq 600);do if test -e /lab/forgetting;then break;fi;sleep .1;done
test -e /lab/forgetting||{ view;ctl '{"Action":"orphanRules"}';exit 1; }
test "$(gone alice Removing)" = 1
refuse 'in progress' "$(one keepDeleted alice)"
stop -KILL;rm /lab/wait;sleep .5
start
until_is alice Name none
test "$(snapshots $local/alice)$(snapshots /storage/mirror)" = 00
test ! -e /etc/thebackup/alice.json
record=$(ls /var/lib/thebackup/retired/alice-*.json)
id=$(field '$d->{ID}' <"$record")
test ! -e "/var/lib/thebackup/$id"
test "$(ctl '{"Action":"list"}'|field 'join " ",sort map{$_->{Name}}@{$d->{Accounts}}')" = 'bob carol dave'
test "$(snapshots $local/bob)" -ge 1;test "$(gone bob Keep,Count)" = '1|1'
stop;start
test "$(ctl '{"Action":"orphanRules"}'|field '$d->{OrphanRules}[0]{State}')" = Complete
echo 'PASS: every copy goes, also after a crash, and other accounts keep theirs'

# The administrator deletes at once. A protected backup stays.
ctl '{"Action":"backup","Account":"dave"}' >/dev/null;finish dave
pin=$(ctl '{"Action":"status","Account":"dave"}'|field '$d->{State}{Points}[0]{ID}')
pinned(){ printf '{"Action":"annotate","Account":"dave","ID":"%s","Annotation":{"Pinned":%s,"Note":"law"}}' "$pin" "$1"; }
ctl "$(pinned true)" >/dev/null
refuse 'list of deleted accounts changed' '{"Action":"removeDeleted","Account":"dave","Approval":"","Confirmation":"dave"}'
delete dave
mv /lab/former/dave /home/dave
until_is dave Issue 'An account, home directory*'
refuse 'home directory' "$(one removeDeleted dave)"
mv /home/dave /lab/former/dave
refuse 'invalid' "$(one removeDeleted dave bob)"
# A removal that still waits stops when the rule changes or the account is kept.
queue(){ ctl "$(printf '{"Action":"queueLimits","Limits":{"Paused":%s,"Workers":2,"BackupWorkers":2}}' "$1")" >/dev/null; }
queue true
for change in rule keep;do
 ctl "$(one removeDeleted dave)" >/dev/null
 test "$(gone dave Removing)" = 1
 if test $change = rule;then ctl "$(rule '{"Mode":"ask","Email":"boss@example.test"}' ',"Targets":["bob"]')" >/dev/null
 else ctl "$(one keepDeleted dave)" >/dev/null;ctl "$(one releaseDeleted dave)" >/dev/null;fi
 test "$(gone dave Removing,Count)" = '|2'
done
queue false;sleep 2
test "$(gone dave Removing,Count)" = '|2';test "$(snapshots $local/dave)" = 2
ctl "$(rule "$expire" ',"Agree":true,"Targets":["bob"]')" >/dev/null
ctl "$(one removeDeleted dave)" >/dev/null
until_is dave Protected,Count,Removing '1|1|'
test "$(snapshots $local/dave)" = 1
test "$(gone dave Due)" = ''
echo 'PASS: deleting at once needs the right name and leaves protected backups'

# Kept accounts can go later, after another email and week.
ctl "$(one releaseDeleted bob)" >/dev/null
until_is bob Keep ''
back_since bob 400;until_is bob Warned '20*'
test "$(days "$(gone bob Due)")" = 7
ctl "$(one keepDeleted bob)" >/dev/null
test "$(gone bob Keep,Warned)" = '1|'
ctl "$(rule '{"Mode":""}' ',"Targets":["bob"]')" >/dev/null
test "$(view|field 'join "|",$d->{Deleted}{Mode},$d->{Deleted}{Email}//""')" = '|'
back_since bob 400 300;sleep 1
test "$(gone bob Count)" = 1

# A new customer gets the old name and a place of their own.
account alice "$(date +%s)"
ctl "$(on alice)" >/dev/null;finish alice
new=$(field '$d->{Repo}' </etc/thebackup/alice.json)
[[ $new = $local/alice-* ]];test "$(snapshots "$new")" -ge 1;test "$(snapshots $local/alice)" = 0
# An unreadable rule removes nothing and says so.
stop;echo '{"Mode":"expire"}' >/var/lib/thebackup/deleted-accounts.json;chmod 600 /var/lib/thebackup/deleted-accounts.json;start
refuse 'nothing is deleted' '{"Action":"deletedAccounts"}'
ctl '{"Action":"list"}' >/dev/null
echo 'PASS: kept accounts, a reused name and an unreadable rule'
