# Runs only inside the disposable groups.sh fixture.
test -e /.dockerenv && test -e /etc/thebackup/alice.json
library(){ ctl root '{"Action":"accountFilters"}'; }
libraryAction(){
 printf '{"Action":"%s","SavedFilter":%s,"Approval":"%s"}' "$1" "$2" "${3:-}"
}
libraryEntry(){
 library | perl -MJSON::PP -0777 -ne 'my $d=decode_json($_)->{Filters}[0];delete $d->{UsedBy};print encode_json($d);'
}
links(){
 library | perl -MJSON::PP -0777 -ne 'my $f=decode_json($_)->{Filters}[0];
 print encode_json({Field=>"saved",Values=>[$f->{ID}],Version=>$f->{Version}});'
}
jobRequest(){
 local linked
 linked=$(links)
 printf '{"Action":"saveGroup","Group":{"Plan":{"Name":"%s","Scope":{"Parts":["home"]},"Disabled":%s,"Monitor":{"GapMinutes":75}},"Filter":{"Status":"active","Rows":[[%s]%s]},"Enrol":"%s"}}' "$1" "$2" "$linked" "$3" "$4"
}
create='{"Name":"Shop package","Filter":{"Status":"active","Rows":[[{"Field":"package","Values":["shop"]}]]}}'
for actor in alice partner;do
 deny "$actor" '{"Action":"accountFilters"}'
 deny "$actor" "$(libraryAction previewAccountFilter "$create")"
 deny "$actor" "$(libraryAction saveAccountFilter "$create")"
done
test ! -f /etc/thebackup/account-groups
ctl root "$(libraryAction previewAccountFilter "$create")" |perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{FilterImpact};die unless join(",",map {$_->{Name}} @{$d->{Selection}{Members}}) eq "alice,carol" && !$d->{Jobs};'
test ! -f /etc/thebackup/account-groups
ctl root "$(libraryAction saveAccountFilter "$create")" >/dev/null
test "$(stat -c '%U:%a' /etc/thebackup/account-groups)" = root:600
deny root "$(libraryAction saveAccountFilter "$create")"
deny root "$(libraryAction saveAccountFilter '{"Name":"Bad","Filter":{"All":false,"Status":"active"}}')"
entry=$(libraryEntry)
link=$(links)
deny root "$(libraryAction saveAccountFilter "$(printf '{"Name":"Nested","Filter":{"Status":"active","Rows":[[%s]]}}' "$link")")"
deny partner "$(libraryAction removeAccountFilter "$entry")"
saveA=$(jobRequest "Daily stores" false "" "")
saveB=$(jobRequest "All partner stores" true ',[{"Field":"owner","Values":["partner"]}]' local)
ctl root "$saveA" >/dev/null
ctl root "$saveB" >/dev/null
library|perl -MJSON::PP -0777 -ne 'my $d=decode_json($_)->{Filters};die unless @$d==1 && join(",",@{$d->[0]{UsedBy}}) eq "All partner stores,Daily stores";'
deny root "$(libraryAction removeAccountFilter "$entry")"
stop
start
preview "$(first)"|perl -MJSON::PP -0777 -ne 'my $m=decode_json($_)->{GroupPreview}{Members};die unless join(",",map {$_->{Name}} @$m) eq "alice,carol";'
notShop=$(printf '{"Filter":{"Status":"active","Rows":[[%s]]}}' "$link"|perl -MJSON::PP -0777 -ne 'my $g=decode_json($_);$g->{Filter}{Rows}[0][0]{Exclude}=JSON::PP::true; print encode_json($g)')
preview "$notShop"|perl -MJSON::PP -0777 -ne 'my $m=decode_json($_)->{GroupPreview}{Members};die unless join(",",map {$_->{Name}} @$m) eq "bob";'
echo 'PASS: root-only filter creation, compound links, inverse selection, usage, restart and deletion guard'
limits true
old=$(first)
stale=$(run_request)
ctl root "$stale" >/dev/null
waitjob alice Queued
waitjob carol Queued
edit=$(printf %s "$entry"|perl -MJSON::PP -0777 -ne '
 my $f=decode_json($_);$f->{Filter}{Rows}[0][0]{Values}=["blog"];print encode_json($f);')
impact(){ ctl root "$(libraryAction previewAccountFilter "$1")"; }
approval(){ impact "$1"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{FilterImpact}{Approval}'; }
impact "$edit"|perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{FilterImpact};my($a,$b)=@{$d->{Jobs}};
 die unless $a->{Before}==2 && $a->{After}==1 && $a->{Added}[0] eq "bob" && join(",",@{$a->{Removed}}) eq "alice,carol";
 die unless $b->{Paused} && $b->{Before}==1 && $b->{After}==1 && $b->{Removed}[0] eq "alice" && $b->{Added}[0] eq "bob";'
deny root "$(libraryAction saveAccountFilter "$edit")"
staleedit=$(libraryAction saveAccountFilter "$edit" "$(approval "$edit")")
record bob partner shop
deny root "$staleedit"
record bob partner blog
record partner partner blog
deny root "$staleedit"
impact "$edit"|perl -MJSON::PP -0777 -ne 'my $b=decode_json($_)->{FilterImpact}{Jobs}[1];die unless $b->{New}[0] eq "partner"'
test ! -e /etc/thebackup/partner.json
record partner root reseller
ctl root "$(libraryAction saveAccountFilter "$edit" "$(approval "$edit")")" >/dev/null
deny root "$staleedit"
deny root "$stale"
deny root "$saveA"
deny root "$(printf '{"Action":"saveGroup","Group":%s}' "$old")"
deny root "$(printf '{"Action":"previewGroup","Group":%s}' "$old")"
test ! -e /etc/thebackup/partner.json
limits false
waitjob alice Cancelled
waitjob carol Cancelled
test ! -e /tmp/captures
stop
start
ctl root "$(run_request)" >/dev/null
waitjob bob Completed
test "$(cat /tmp/captures)" = bob
point=$(status bob|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
folder=$(thebackup recover bob "$point")
grep -qx bob "$folder/homedir/index.php"
test ! -e "$folder/mysql"
if ctl bob '{"Action":"status","Account":"bob"}'|grep -Eq 'Shop package|Daily stores|All partner stores|UsedBy|GroupVersion';then exit 1;fi
echo 'PASS: membership diff, new enrolment preview, stale decisions refused, old queue cancelled, verified recovery of newly included account'
rename=$(libraryEntry|perl -MJSON::PP -0777 -ne 'my $f=decode_json($_);$f->{Name}="Blog sites";print encode_json($f);')
prior=$(first|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Version}')
ctl root "$(libraryAction saveAccountFilter "$rename" "$(approval "$rename")")" >/dev/null
first |V="$prior" perl -MJSON::PP -0777 -ne 'my $d=decode_json($_);die unless $d->{Version} eq $ENV{V} && $d->{Report}{Queued}==1'
quota=$(libraryEntry|perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);$d->{Filter}{Rows}=[[{Field=>"disk",Values=>["10000"]}],[{Field=>"inodes",Values=>["10"]}]];print encode_json($d);')
touch /tmp/quota-reads
impact "$quota" |perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{FilterImpact};die unless @{$d->{Jobs}}==2 && $d->{Selection}{Members}[0]{Name} eq "alice";'
test "$(sort /tmp/quota-reads)" = "$(printf '%s\n' alice bob carol partner)"
rm /tmp/quota-reads
echo 'PASS: reviewed multiple quota rules across two linked jobs with one quota request per account'
for i in 1 2;do ctl root "$(printf '{"Action":"removeGroup","Group":%s}' "$(first)")" >/dev/null;done
ctl root "$(libraryAction removeAccountFilter "$(libraryEntry)")" >/dev/null
stop
start
test "$(groups|perl -MJSON::PP -0777 -ne 'my $d=decode_json($_);print scalar @{$d->{Groups}}+scalar @{$d->{Filters}};')" = 0
thebackup points bob|grep -q "$point"
echo 'PASS: rename preserved monitoring and job receipts, unlinked filter removed without touching recovery points'

# Hold the actual synthetic packager between matching and publication.
cat >/usr/local/cpanel/scripts/paused-package <<'SCRIPT'
#!/bin/bash
set -eu
touch /tmp/in-package
for i in $(seq 500);do if ! test -e /tmp/hold;then break;fi;sleep .1;done
exec /usr/local/cpanel/scripts/pack-original "$@"
SCRIPT
chmod 755 /usr/local/cpanel/scripts/paused-package
mv /usr/local/cpanel/scripts/pkgacct /usr/local/cpanel/scripts/pack-original
mv /usr/local/cpanel/scripts/paused-package /usr/local/cpanel/scripts/pkgacct
ctl root "$(libraryAction saveAccountFilter '{"Name":"Single shop","Filter":{"Status":"active","Rows":[[{"Field":"account","Values":["alice"]}]]}}')" >/dev/null
touch /tmp/hold
# Midnight must not pass during the test, so use a place where it is about noon.
ZONE=$(printf 'Etc/GMT%+d' $((10#$(date -u +%H)-12)))
export ZONE
scheduled=$(jobRequest "Daily" false "" ""|perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);$d->{Group}{Plan}{Times}=[{At=>"00:00",Calendar=>{Zone=>$ENV{ZONE}}}];print encode_json($d);')
ctl root "$scheduled" >/dev/null
for i in $(seq 400);do if test -e /tmp/in-package;then break;fi;sleep .1;done
test -e /tmp/in-package
change=$(libraryEntry|perl -MJSON::PP -0777 -ne '
 my $f=decode_json($_);$f->{Filter}{Rows}[0][0]{Values}=["carol"];print encode_json($f);')
ctl root "$(libraryAction saveAccountFilter "$change" "$(approval "$change")")" >/dev/null
rm /tmp/hold
waitjob alice Cancelled
status alice|perl -MJSON::PP -0777 -ne '
 my $s=decode_json($_)->{State};die if @{$s->{Points}};die unless $s->{Jobs}[0]{Action} eq "scheduled";'
stop
start
first|perl -MJSON::PP -0777 -ne '
 my $g=decode_json($_);die if $g->{Report};die unless $g->{Plan}{Times}[0]{Last};'
ctl root "$(run_request)" >/dev/null
waitjob carol Completed
test "$(grep -c ^carol$ /tmp/captures)" = 1
status carol |perl -MJSON::PP -0777 -ne '
 my $s=decode_json($_)->{State};die unless $s->{Jobs}[0]{Action} eq "backup" && @{$s->{Points}}==1;'
echo 'PASS: filter edit during packaging stopped publication, kept the scheduled slot and used the new match on the next run'
stop
perl -MJSON::PP -0777 -i -pe '
 my $b=decode_json($_);$b->{Jobs}[0]{Filter}{Rows}[0][0]{Version}="a"x64;$_=encode_json($b);' /etc/thebackup/account-groups
if timeout 5 thebackup serve >/tmp/refused 2>&1;then exit 1;fi
grep -q 'invalid request' /tmp/refused
echo 'PASS: inconsistent saved filter and job references blocked startup'
