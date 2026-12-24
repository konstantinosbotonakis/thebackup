#!/bin/bash
# Time the WHM list with 1,000 enrolled synthetic identities. No repository
# operations or cPanel installation are required for an overview.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /run/thebackup /var/cpanel/{users,suspended}
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
export PATH=/usr/local/thebackup:$PATH
umask 077
perl -MJSON::PP -e '
 open my $users,">>","/etc/passwd" or die;
 for my $i(1..1000){
  my $user="site$i";my $id=20000+$i;
  my $key=sprintf "%064x",$i;
  my $uid=$id+($i%20==1?10000:0);
  print $users join(":",$user,"x",$uid,$id,"","/home/$user","/sbin/nologin"),"\n";
  my $created=$id+($i%20==0?1:0);
  open my $cp,">","/var/cpanel/users/$user" or die;
  print $cp "STARTDATE=$created\nOWNER=root\nDNS=$user.test\n";close $cp or die;
  open my $file,">","/etc/thebackup/$user.json" or die;
  print $file encode_json({Name=>$user,ID=>$key,UID=>$id,GID=>$id,Home=>"/home/$user",Created=>"$id",Repo=>"/tmp/unused/$user"});close $file or die;
  open my $f,">","/etc/thebackup/$key.key" or die;print $f "fixture-only\n";close $f or die;
 }
 close $users or die;
'
thebackup serve &
pid=$!
trap 'kill "$pid";wait "$pid"' EXIT
for i in $(seq 500);do if test -S /run/thebackup/panel.sock;then break;fi;sleep .1;done
for run in 1 2 3;do
 before=$(date +%s%3N)
 thebackup ctl <<<'{"Action":"list"}' >/tmp/list
 elapsed=$(( $(date +%s%3N)-before ))
 perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{Accounts};die unless @$d==1000;
 for(@$d){
  my ($n)=$_->{Name}=~/^site(\d+)$/;
  die unless $n && !$_->{Missing} && !!$_->{Changed}==($n%20==0||$n%20==1||($n==2&&-e "/tmp/change"));
 }' /tmp/list
 echo "PASS: $run | 1,000 WHM identities and reuses in $elapsed ms"
 if test "$run" = 1;then sed -i "s/STARTDATE=20002/STARTDATE=123/" /var/cpanel/users/site2;touch /tmp/change;fi
done
test ! -e /tmp/unused
