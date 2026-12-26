#!/usr/bin/perl
# Isolated UAPI adapter over the lab's virtual users. ProFTPD authenticates
# these users. Quotas are UAPI fixtures only, not a ProFTPD enforcement claim.
use strict;
use warnings;
use JSON::PP;
# The same file stands in for uapi, which is the only way to a batch.
my $cli=$0=~m{/uapi$};
die unless -e '/.dockerenv' && join(' ',@ARGV) eq ($cli?'--output=json --input=json --user=alice Batch strict':'--output=json --input=json uapi_cpanel');
my $input=decode_json(do { local $/; <STDIN> });
@$input{qw(cpanel.user cpanel.module cpanel.function)}=qw(alice Batch strict) if $cli;
my $module=$input->{'cpanel.module'};
my $fn=$input->{'cpanel.function'};
die unless $input->{'cpanel.user'} eq 'alice';
umask 0077;
open my $calls,'>>','/lab/calls' or die;print $calls "$fn\n";close $calls;
sub reply {
 my ($data,$status)=@_;
 my $answer={status=>$status,errors=>$status?undef:['rejected'],data=>$data};
 print encode_json($cli?{result=>$answer}:{metadata=>{result=>1},data=>{uapi=>$answer}});
 exit;
}
if ($module eq 'Features'){
 die unless $fn eq 'has_feature' && $input->{name} eq 'ftpaccts';
 reply(undef,-e '/lab/disabled'?0:1);
}
if ($module eq 'DomainInfo'){
 die unless $fn eq 'list_domains' && $input->{hide_temporary_domains} eq '1';
 reply({main_domain=>(-e '/lab/reassigned'?'elsewhere.test':'example.test'),addon_domains=>[],parked_domains=>[],sub_domains=>[]},1);
}
die unless $module eq 'Ftp' || $module eq 'Batch' && $fn eq 'strict';
my $quota= -e '/lab/simulate-quotas' ? 1:0;
if ($fn eq 'get_ftp_daemon_info') {
 reply({name=>$quota?'pure-ftpd':'proftpd',enabled=>1,supports=>{quota=>$quota}},1);
}
my ($uid,$gid)=(getpwnam('alice'))[2,3];
my $file='/lab/ftp-users';
open my $f,'<',$file or die;
my %users;
while (<$f>) {
 chomp;
 my @row=split /:/;
 die unless @row==7;
 $users{$row[0]}=\@row;
}
close $f;
sub exact {
 my ($q)=@_;
 my $row=$users{$q->{account}.'@'.$q->{domain}};
 die unless $quota && $row && $row->[2]==$uid;
 return "$row->[4]";
}
if ($fn eq 'strict'){
 reply(undef,0) unless $cli;
 my $n=scalar(keys %$input)-3;
 die unless $n>1 && $n<=32;
 reply(undef,0) if -e '/lab/no-batch';
 reply([map {
  my ($m,$f,$q)=@{decode_json($input->{sprintf 'command-%03d',$_})};
  die unless $m eq 'Ftp' && $f eq 'get_quota';
  {status=>1,errors=>undef,data=>exact($q)}
 } 0..$n-1],1);
}
reply(exact($input),1) if $fn eq 'get_quota';
if ($fn eq 'list_ftp_with_disk'){
 my @data=({accttype=>'main',serverlogin=>'alice',login=>'alice'},
  {accttype=>'anonymous',serverlogin=>'anonymous@example.test',login=>'anonymous'},
  {accttype=>'logaccess',serverlogin=>'alice_logs@example.test',login=>'alice_logs'});
 for my $login (sort keys %users){
  my $r=$users{$login};
  next unless $r->[2]==$uid;
  my ($short,$domain)=split /\@/,$login;
  my $rel=$r->[5];$rel=~s{^/home/alice/}{};
  # cPanel keeps bytes. A limit of 500 MB shows as 476.84.
  my $limit=sprintf("%.2f",$r->[4]*1000000/1048576);
  push @data,{accttype=>'sub',login=>$short,serverlogin=>$login,dir=>$r->[5],reldir=>$rel,_diskquota=>$limit,diskquota=>$r->[4]?$limit:'unlimited'};
 }
 reply(\@data,1);
}
die unless $input->{domain} eq 'example.test' && $input->{user}=~/^(sync\.team|publish|upload|sender)$/;
die if -e '/lab/reassigned';
my $login=$input->{user}.'@'.$input->{domain};
my $row=$users{$login};
my $dir=$input->{homedir}||'';
if ($dir ne ''){die unless $dir=~m{^public_html/(incoming|old|shared|new|media)$} && -d "/home/alice/$dir" && !-l "/home/alice/$dir"}
my $method=$fn;
if ($fn eq 'add_ftp') {
 die if $row || !$dir || $input->{disallowdot}!=0;
 die unless exists($input->{pass}) != exists($input->{pass_hash});
 die unless exists($input->{quota})==$quota;
 my $hash;
 if (exists $input->{pass_hash}) {
  $method.='-preserve';
  $hash=$input->{pass_hash};
 } else {
  $method.='-reset';
  die unless length($input->{pass})>=32;
  open my $rand,'<','/dev/urandom' or die;
  read($rand,my $bytes,8)==8 or die;
  $hash=crypt($input->{pass},'$6$'.unpack('H*',$bytes).'$');
 }
 die unless $hash=~/^\$6\$/ && $hash!~/:/;
 $users{$login}=[$login,$hash,$uid,$gid,$input->{quota}||0,"/home/alice/$dir",'/bin/false'];
} elsif ($fn eq 'set_homedir') {
 die unless $row && $dir;
 reply(undef,0) if -e '/lab/reject-folder';
 $row->[5]="/home/alice/$dir";
} elsif ($fn eq 'set_quota'){
 die unless $quota && $row && $input->{quota}=~/^\d+$/;
 $row->[4]=$input->{quota};
} else {die "unexpected operation"}
open my $log,'>>','/lab/operations' or die;
print $log "$method\n";close $log;
open my $out,'>',"$file.next" or die;
for my $name(sort keys %users){print $out join(':',@{$users{$name}})."\n"}
close $out or die;rename "$file.next",$file or die;
exit 1 if -e '/lab/lost-ack';
reply(undef,1);
