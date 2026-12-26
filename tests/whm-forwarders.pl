#!/usr/bin/perl
# The two lookup tables are also read by the isolated Exim test router.
use strict;
use warnings;
use JSON::PP;
# The same file stands in for uapi, which is the only way to a batch.
my $cli=$0=~m{/uapi$};
die unless -e '/.dockerenv' && -e '/lab/addresses' && join(' ',@ARGV) eq ($cli?'--output=json --input=json --user=alice Batch strict':'--output=json --input=json uapi_cpanel');
my $input=decode_json(do { local $/; <STDIN> });
@$input{qw(cpanel.user cpanel.module cpanel.function)}=qw(alice Batch strict) if $cli;
my ($user,$mod,$fn)=@$input{qw(cpanel.user cpanel.module cpanel.function)};
die unless $user eq 'alice';
open my $calls,'>>','/lab/calls' or die;print $calls "$fn\n";close $calls;
sub reply {
 my ($data,$ok)=@_;
 my $answer={status=>$ok,errors=>$ok?undef:['unavailable'],data=>$data};
 print encode_json($cli?{result=>$answer}:{metadata=>{result=>1},data=>{uapi=>$answer}});
 exit;
}
my @owned=('example.test','other.test','protected.test');
push @owned,'shop.test' unless -e '/lab/moved';
push @owned,map {"domain$_.test"} 1..64 if -e '/lab/many';
if ($mod eq 'Features'){
 die unless $fn eq 'has_feature';
 reply(undef,-e '/lab/no-feature'?0:1) if $input->{name} eq 'address_forward_test';
 reply(undef,-e '/lab/no-domain'?0:1) if $input->{name} eq 'emaildomainfwd';
 die;
}
if ($mod eq 'Branding'){
 die unless $fn eq 'get_application_information' && $input->{app_key} eq 'forwarders';
 reply({feature=>'address_forward_test'},1);
}
if ($mod eq 'DomainInfo'){
 die unless $fn eq 'list_domains' && $input->{hide_temporary_domains} eq '1';
 my $main=shift @owned;
 reply({main_domain=>$main,addon_domains=>\@owned,parked_domains=>[],sub_domains=>[]},1);
}
sub table {
 my ($file)=@_;
 open my $f,'<',$file or die;
 my %rules;
 while (<$f>) {
  chomp;
  my ($from,$to)=split /: /,$_,2;
  die unless defined $to;
  $rules{$from}=[split /, /,$to];
 }
 close $f;
 return %rules;
}
reply(undef,0) if -e '/lab/no-mail';
if($mod eq 'Batch' && $fn eq 'strict'){
 # Through WHM, the real one cannot load the module Email here.
 reply(undef,0) unless $cli;
 my @out;
 my $n=scalar(keys %$input)-3;
 die unless $n>=1 && $n<=32;
 for my $i (0..$n-1){
  my ($module,$name,$args)=@{decode_json($input->{sprintf "command-%03d",$i})};
  die unless $module eq 'Email' && ($name eq 'list_forwarders'||$name eq 'list_domain_forwarders');
  my $isdomain=$name eq 'list_domain_forwarders';
  my $domain=$args->{domain};
  die if !$isdomain && !grep {$_ eq $domain} @owned;
  my %rules=table($isdomain?'/lab/domains':'/lab/addresses');
  my @all;
  for my $from (sort keys %rules) {
   my $d=$from; $d=~s/.*@//;
   next unless grep {$_ eq $d} @owned;
   next unless $isdomain || $d eq $domain;
   for my $target(@{$rules{$from}}){push @all,{dest=>$from,forward=>$target}}
  }
  push @all,{dest=>'outside@bob.test',forward=>'bad@external.test'} if -e '/lab/wrong-scope';
  push @out,{status=>1,errors=>undef,data=>\@all};
 }
 if(-e '/lab/many'){
  open my $batch,'>>','/lab/batches' or die;print $batch "$n\n";close $batch;
 }
 pop @out if -e '/lab/short-batch';
 reply(\@out,1);
}
die unless $mod eq 'Email';
my $domain=$input->{domain};
my $isdomain=$fn=~/domain_forwarder/;
my $file=$isdomain?'/lab/domains':'/lab/addresses';
my %rules=table($file);
my ($from,$to);
if($fn eq 'add_forwarder'){
 die unless $input->{fwdopt} eq 'fwd' && $input->{email}=~/\@\Q$domain\E$/;
 ($from,$to)=@$input{qw(email fwdemail)};
}elsif($fn eq 'delete_forwarder'){
 ($from,$to)=@$input{qw(address forwarder)};
}elsif($fn eq 'add_domain_forwarder'){
 ($from,$to)=@$input{qw(domain destdomain)};
 die if exists $rules{$from};
}elsif($fn eq 'delete_domain_forwarder'){
 $from=$domain;
 die unless exists $rules{$from};
 $to=$rules{$from}[0];
}else{die}
my $d=$from;$d=~s/.*@//;
die unless grep {$_ eq $d} @owned;
die unless $from=~/^[a-z0-9._\@+-]+$/ && $to=~/^[a-z0-9._\@+-]+$/i;
reply(undef,0) if -e '/lab/reject' || ($from eq 'sales@example.test' && -e '/lab/reject-sales');
if ($fn=~/^add/){
 push @{$rules{$from}},$to;
}else{
 die unless grep {$_ eq $to} @{$rules{$from}};
 @{$rules{$from}}=grep {$_ ne $to} @{$rules{$from}};
 delete $rules{$from} unless @{$rules{$from}};
}
open my $events,'>>','/lab/ops' or die;print $events "$fn\n";close $events;
$rules{'drift@example.test'}=['other@external.test'] if -e '/lab/drift';
open my $out,'>',"$file.next" or die;
for my $name(sort keys %rules){print $out $name.': '.join(', ',@{$rules{$name}})."\n"}
close $out or die;
chmod 0644,"$file.next";rename "$file.next",$file or die;
exit 1 if -e '/lab/ack-lost';
reply(undef,1);
