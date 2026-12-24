#!/bin/bash
# Time group preview against a private container's account records.
set -euo pipefail
cd "$(dirname "$0")/.."
temp=$(mktemp -d)
trap 'rm -rf -- "$temp"' EXIT
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$temp/thebackup" .
docker build --platform linux/amd64 -t thebackup-test:local - < tests/Dockerfile
docker run --network none --rm --platform linux/amd64 -i \
 -v "$temp/thebackup:/thebackup:ro" thebackup-test:local bash -s <<'LAB'
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel /run/thebackup /var/cpanel/users /var/cpanel/suspended
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
export PATH=/usr/local/thebackup:$PATH
perl -e '
 open my $users, ">>", "/etc/passwd" or die;
 for my $i (1..1000) {
  my $user="site".$i;
  my $id=20000+$i;
  print $users join(":",$user,"x",$id,$id,"","/home/$user","/sbin/nologin"),"\n";
  my $owner=$i%2 ? "partner" : "root";
  my $plan=$i%5 ? "standard" : "premium";
  open my $f, ">", "/var/cpanel/users/$user" or die;
  print $f "STARTDATE=$id\nPLAN=$plan\nOWNER=$owner\nDNS=$user.test\n";
  close $f or die;
 }
 close $users or die;
'
adduser -D partner
printf 'STARTDATE=22\nOWNER=partner\n' >/var/cpanel/users/partner
thebackup serve &
pid=$!
trap 'kill "$pid";wait "$pid"' EXIT
for i in $(seq 100);do if thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then break;fi;sleep .1;done
for run in 1 2 3;do
 before=$(date +%s%3N)
 thebackup ctl <<<'{"Action":"previewGroup","Group":{"Enrol":"local","Filter":{"Status":"active","Rows":[[{"Field":"owner","Values":["partner"]}],[{"Field":"package","Values":["premium"]}]]}}}' >/tmp/matches
 elapsed=$(( $(date +%s%3N)-before ))
 perl -MJSON::PP -0777 -ne '
 my $p=decode_json($_)->{GroupPreview};
 my @names=sort map {die unless $_->{New}; $_->{Name}} @{$p->{Members}};
 my @expected=sort map {"site".$_} grep {$_%2 && $_%5==0} (1..1000);
 die unless @names==100 && join(",",@expected) eq join(",",@names);
 ' /tmp/matches
 echo "PASS: $run | 100 of 1000 accounts in ${elapsed} ms"
 before=$(date +%s%3N)
 thebackup ctl <<<'{"Action":"discover"}' >/tmp/discover
 elapsed=$(( $(date +%s%3N)-before ))
 perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_);
 my $proof=$d->{ResellerApprovals};
 my %unique=map {$_=>1} values %$proof;
 die unless @{$d->{Candidates}}==1001 && keys(%unique)==500 && keys(%$proof)==500;
 for (1..1000){die if (!!$proof->{"site".$_})!=($_%2)}
 ' /tmp/discover
 echo "PASS: $run | verified owner for 500 of 1000 customers in ${elapsed} ms"
done
test -z "$(ls -A /etc/thebackup)"
test ! -e /var/lib/thebackup/repositories
thebackup ctl <<<'{"Action":"saveAccountFilter","SavedFilter":{"Name":"Managed sites","Filter":{"Status":"active","Rows":[[{"Field":"regex","Values":["^site[0-9]+$"]}],[{"Field":"owner","Values":["partner"]}]]}}}' >/tmp/filter
for i in $(seq 10);do
 I=$i perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Filters}[0];
 my $link={Field=>"saved",Values=>[$d->{ID}],Version=>$d->{Version}};
 print encode_json({Action=>"saveGroup",Group=>{Plan=>{Name=>"Managed ".$ENV{I},Disabled=>JSON::PP::true,Scope=>{Parts=>["home"]}},Enrol=>"local",Filter=>{Status=>"active",Rows=>[[$link],[{Field=>"package",Values=>["premium"]}]]}}});' /tmp/filter | thebackup ctl >/dev/null
done
thebackup ctl <<<'{"Action":"accountFilters"}'|perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Filters}[0];die unless @{$d->{UsedBy}}==10;
 delete $d->{UsedBy};$d->{Filter}{Rows}[1][0]{Values}=["root"];
 print encode_json({Action=>"previewAccountFilter",SavedFilter=>$d});' >/tmp/change
before=$(sha256sum /etc/thebackup/account-groups)
for run in 1 2 3;do
 start=$(date +%s%3N)
 thebackup ctl </tmp/change >/tmp/impact
 elapsed=$(( $(date +%s%3N)-start ))
 perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{FilterImpact};die unless @{$d->{Jobs}}==10 && $d->{RulesChanged};
 my @sites=map {"site".$_} (1..1000);
 my @even=sort grep {/[02468]$/} @sites;
 my @add=grep {/0$/} @even;
 my @drop=sort grep {/5$/} @sites;
 die unless join(",",map {die unless $_->{New};$_->{Name}} @{$d->{Selection}{Members}}) eq join(",",@even);
 for my $j (@{$d->{Jobs}}){
  die unless $j->{Paused} && $j->{Before}==100 && $j->{After}==100;
  die unless join(",",@{$j->{Added}}) eq join(",",@add) && join(",",@{$j->{New}}) eq join(",",@add);
  die unless join(",",@{$j->{Removed}}) eq join(",",@drop);
 }' /tmp/impact
 echo "PASS: $run | 10 linked jobs across 1000 accounts, 100 joining and 100 leaving per job in $elapsed ms"
done
test "$before" = "$(sha256sum /etc/thebackup/account-groups)"
test ! -e /var/lib/thebackup/repositories
LAB
