#!/bin/bash
# Called only by the synthetic hooks fixture with two enrolled accounts.
set -Eeuo pipefail
test -e /.dockerenv && test -e /lab/service.log && test -n "$pid"
trap 'echo "Reassignment failure at $LINENO";tail -5 /lab/service.log' ERR
mkdir -p /var/cpanel/suspended
printf '{"newstore":"/lab/generations"}\n' >/etc/thebackup/destinations
chmod 600 /etc/thebackup/destinations
record(){
 printf 'STARTDATE=%s\nOWNER=partner\nDNS=%s-%s.test\n' "$2" "$1" "$2" >"/var/cpanel/users/$1"
}
field(){ FIELD=$1 perl -MJSON::PP -0777 -ne 'my $o=decode_json($_);for(split /\./,$ENV{FIELD}){ $o=ref($o) eq "ARRAY"?$o->[$_]:$o->{$_} } print $o//""'; }
get(){ ctl "$1" "$(printf '{"Action":"status","Account":"%s"}' "$2")"; }
full(){
 ctl root "$(printf '{"Action":"backup","Account":"%s"}' "$1")" >/dev/null
 waitjob Completed "$1"
 get root "$1"|field State.Points.0.ID
}
hash(){
 (cd /tmp;find store-alice store-bob /lab/generations -type f ! -path '*/locks/*' -print0|sort -z|xargs -0 sha256sum)|sha256sum
}
candidates='{"Action":"historyCandidates","Targets":["alice","bob"]}'
review(){ ctl root "$candidates"; }
dates(){
 local revision
 revision=$(review|field HistoryRows."$2".View.Revision)
 ctl root "$(printf '{"Action":"historyDates","Account":"%s","Approval":"%s"}' "$1" "$revision")"
}
record alice 123
record bob 123
ctl root '{"Action":"policy","Account":"alice","OnDemand":true,"DatabaseRecovery":true}' >/dev/null
old=$(full alice)
bob=$(full bob)
record alice 200
split=$(ctl root '{"Action":"histories","Account":"alice"}'|perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Histories};my ($profile)=grep {$_->{Name} eq "newstore"} @{$d->{Destinations}};die unless $profile;
 print encode_json({Action=>"separateHistory",Account=>"alice",Confirmation=>"alice",ID=>$d->{Entries}[0]{ID},Destination=>"newstore",Approval=>$profile->{Approval}})')
ctl root "$split" >/dev/null
new=$(full alice)
test "$old" != "$new" && test "${#bob}" = 64
record alice 300
record bob 400
original=$(hash)
# Bulk browser fixture ready
deny ctl partner "$candidates"
deny ctl bob "$candidates"
deny ctl root '{"Action":"historyCandidates","Targets":["alice","alice"]}'
deny get alice alice
deny get partner alice
deny get bob bob
touch /var/cpanel/suspended/bob
review | perl -MJSON::PP -0777 -ne 'my $r=decode_json($_)->{HistoryRows};die unless $r->[1]{Issue}=~/suspended/ && !$r->[1]{View} && @{$r->[0]{View}{Entries}}==2'
rm /var/cpanel/suspended/bob
dates alice 0|perl -MJSON::PP -0777 -ne '
 my $row=decode_json($_)->{HistoryRows}[0];
 die if /store-alice|store-bob|\/tmp|RepositoryIDs|\.key|ResellerVersion/;
 die unless $row->{Recent} eq $row->{View}{Entries}[0]{ID} && 2==grep {$_->{Latest}&&$_->{Count}==1} @{$row->{View}{Entries}}'
echo 'PASS: multiple generations verified against both encrypted repositories, suspended account skipped and reseller access denied'
makehold(){
 review|INDEX="$1" perl -MJSON::PP -0777 -ne '
 my $rows=decode_json($_)->{HistoryRows};
 my @choices;
 for my $r (@$rows){
  my $entry=$r->{View}{Entries}[$r->{Account} eq "alice"?$ENV{INDEX}:0];
  die unless $entry->{Select};
  push @choices,{Account=>$r->{Account},ID=>$entry->{ID},Approval=>$entry->{Select},Latest=>$r->{Account} eq "bob"?JSON::PP::true:JSON::PP::false};
 }
 print encode_json({Action=>"holdHistories",Confirmation=>"HOLD 2",Choices=>\@choices})'
}
hold=$(makehold 1)
deny ctl alice "$hold"
deny ctl root "${hold/HOLD 2/HOLD 1}"
deny ctl root "$(printf %s "$hold"|perl -MJSON::PP -0777 -ne 'my $q=decode_json($_);$q->{Choices}[0]{ID}=$q->{Choices}[1]{ID};print encode_json($q)')"
record bob 402
deny ctl root "$hold"
test "$(ctl root '{"Action":"histories","Account":"alice"}'|field Histories.Entries.0.Created)" = 200
record bob 400
held=$(ctl root "$hold")
deny ctl root "$hold"
printf %s "$held"|perl -MJSON::PP -0777 -ne '
 my ($a,$b)=@{decode_json($_)->{HistoryRows}};
 die unless $a->{VerifyOwner} && $b->{VerifyOwner} && $a->{Recovery}{PreviousCreated}==123 && $a->{Recovery}{CurrentCreated}==300 && $b->{Recovery}{CurrentCreated}==400;
 die if $a->{Recovery}{ResellerRetained} || $b->{Recovery}{ResellerRetained};
 die unless grep {$_ eq "On-demand backup"} @{$a->{Recovery}{Access}}'
deny get alice alice
deny get bob bob
test "$(hash)" = "$original"
echo 'PASS: cross-account choice, bad count and stale second identity rejected before the first hold, explicit older generation and verified newest both held'
stop
start
held=$(ctl root "$(makehold 0)")
activate=$(printf %s "$held"|HOLD="$(makehold 0)" perl -MJSON::PP -0777 -ne '
 my $q=decode_json($ENV{HOLD});my $r=decode_json($_)->{HistoryRows};
 for my $i (0,1){
  my $choice=$q->{Choices}[$i];delete $choice->{Latest};$choice->{Approval}=$r->[$i]{Recovery}{Approval};
  $choice->{Rebind}=JSON::PP::true;$choice->{OwnerChecked}=JSON::PP::true;
 }
 $q->{Action}="activateHistories";$q->{Confirmation}="ACTIVATE 2";print encode_json($q)')
deny ctl partner "$activate"
deny ctl root "${activate/\"OwnerChecked\":true/\"OwnerChecked\":false}"
deny ctl root "${activate/\"Rebind\":true/\"Rebind\":false}"
sed -i 's/OWNER=partner/OWNER=root/' /var/cpanel/users/bob
deny ctl root "$activate"
deny get alice alice
record bob 400
# Stop at the real repository check to exercise two TOCTOU boundaries.
# Only this isolated fixture uses a wrapper. The encrypted store is untouched.
cat >/usr/local/thebackup/restic <<'WRAP'
#!/bin/sh
set -eu
for op in "$@"; do
 if [ "$op" = check ];then
  touch /lab/checking
  for i in $(seq 600);do if test -f /lab/go;then exec /restic "$@";fi;sleep .1;done
  exit 1
 fi
done
exec /restic "$@"
WRAP
chmod 755 /usr/local/thebackup/restic
single=$(printf %s "$activate"|perl -MJSON::PP -0777 -ne 'my $o=decode_json($_);pop @{$o->{Choices}};$o->{Confirmation}="ACTIVATE 1";print encode_json($o)')
ctl root "$single" >/lab/outcome &
client=$!
for i in $(seq 250);do if test -f /lab/checking;then break;fi;sleep .1;done
test -f /lab/checking
ctl root "$single" >/lab/duplicate
sed -i 's/OWNER=partner/OWNER=root/' /var/cpanel/users/alice
deny get alice alice
touch /lab/go
wait "$client"
for attempt in outcome duplicate;do
 perl -MJSON::PP -0777 -ne 'my $a=decode_json($_)->{HistoryRows}[0];die unless $a->{Issue} && !$a->{Activated}' "/lab/$attempt"
done
cp /restic /usr/local/thebackup/restic
record alice 300
stop;start
deny get alice alice
echo 'PASS: owner change during a repository check and concurrent duplicate approval both left the account on hold after restart'

# An unavailable repository blocks that binding without granting access to
# its previous owner or rolling back another verified account.
mv /tmp/store-bob /tmp/bob-offline
result=$(ctl root "$activate")
printf %s "$result"|perl -MJSON::PP -0777 -ne 'my ($a,$b)=@{decode_json($_)->{HistoryRows}};die unless $a->{Activated} && !$b->{Activated} && $b->{Issue}'
deny get bob bob
mv /tmp/bob-offline /tmp/store-bob
retry=$(printf %s "$activate"|perl -MJSON::PP -0777 -ne 'my $q=decode_json($_);shift @{$q->{Choices}};$q->{Confirmation}="ACTIVATE 1";print encode_json($q)')
test "$(ctl root "$retry"|field HistoryRows.0.Activated)" = 1
deny ctl root "$activate"
deny ctl root "$retry"
stop
start
test "$(get alice alice|field State.Points.0.ID)" = "$old"
test "$(get bob bob|field State.Points.0.ID)" = "$bob"
test "$(get root alice|field State.ExpiryHold)" = 1
test "$(get root bob|field State.ExpiryHold)" = 1
deny get partner alice
deny get alice bob
deny get bob alice
test "$(hash)" = "$original"
echo 'PASS: interrupted review resumed on hold, approvals bound to owner and identity, offline repository isolated, successful bindings survived restart with expiry off and stored bytes unchanged'
