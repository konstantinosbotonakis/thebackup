#!/usr/bin/perl
# Synthetic UAPI transport. Exim reads the resulting default-address table
# and evaluates generated filter files in -bt and -bf test modes only.
use strict;
use warnings;
use JSON::PP;
# The same file stands in for uapi, which is the only way to a batch.
my $cli=$0=~m{/uapi$};
die unless -e '/.dockerenv' && -e '/lab/route-test' && join(' ',@ARGV) eq ($cli?'--output=json --input=json --user=alice Batch strict':'--output=json --input=json uapi_cpanel');
my $q=decode_json(do { local $/; <STDIN> });
@$q{qw(cpanel.user cpanel.module cpanel.function)}=qw(alice Batch strict) if $cli;
my ($account,$mod,$fn)=@$q{qw(cpanel.user cpanel.module cpanel.function)};
die unless $account eq 'alice';
open my $calls,'>>','/lab/calls' or die;print $calls "$fn\n";close $calls;
sub reply {
 my ($data,$ok)=@_;
 my $warn= -e '/lab/warn' && $fn eq 'list_default_address';
 my $answer={status=>$ok,errors=>$ok?undef:['unavailable'],warnings=>$warn?['incomplete']:undef,data=>$data};
 print encode_json($cli?{result=>$answer}:{metadata=>{result=>1},data=>{uapi=>$answer}});
 exit;
}
my @domains=qw(example.test other.test protected.test remote.test keep.test);
push @domains,'shop.test' unless -e '/lab/moved';
# cPanel accepts more characters than we do. Such a mailbox must not stop the rest.
my @boxes=('sales@example.test','inbox@example.test','desk@other.test','o=neil@example.test');
push @boxes,map {"customer$_\@other.test"} 1..96 if -e '/lab/many';
@boxes=grep {$_ ne 'sales@example.test'} @boxes if -e '/lab/removed';
# cPanel joins the features of an app, and has a value for every name.
my %apps=(default_address=>'defaultaddress',global_email_filters=>'unknown_test || global_test',email_filters=>'blockers');
if($mod eq 'Features'){
 die unless $fn eq 'has_feature' && grep {$_ eq $q->{name}} map {split / \|\| /} values %apps;
 reply($q->{name} eq 'unknown_test'?undef:-e "/lab/deny-$q->{name}"?0:1,1);
}
if($mod eq 'Branding'){
 die unless $fn eq 'get_application_information' && $apps{$q->{app_key}};
 reply({feature=>$apps{$q->{app_key}}},1);
}
if($mod eq 'DomainInfo'){
 die unless $fn eq 'list_domains' && $q->{hide_temporary_domains} eq '1';
 my $main=shift @domains;
 reply({main_domain=>$main,addon_domains=>\@domains,parked_domains=>[],sub_domains=>[]},1);
}
reply(undef,0) if -e '/lab/no-mail';
sub read_filters {
 my ($name)=@_;
 $name='alice' unless defined $name;
 die unless $name eq 'alice'||grep {$_ eq $name} @boxes;
 return [] unless -f "/lab/$name.json";
 open my $f,'<',"/lab/$name.json" or die;
 return decode_json(do {local $/;<$f>});
}
sub record {
 open my $log,'>>','/lab/writes' or die;
 print $log "$fn\n";close $log or die;
 if(-e '/lab/hold-write'){
  open my $signal,'>','/lab/handed-off' or die;close $signal;
  for(1..200){last unless -e '/lab/hold-write';select undef,undef,undef,.1}
 }
 exit 1 if -e '/lab/no-ack';
 reply(undef,1);
}
if($mod eq 'Batch' && $fn eq 'strict'){
 # Through WHM, the real one cannot load the module Email here.
 reply(undef,0) unless $cli;
 my @items;
 my $n=scalar(keys %$q)-3;
 die unless $n>0&&$n<=32;
 for my $i(0..$n-1){
  my ($m,$f,$p)=@{decode_json($q->{sprintf "command-%04d",$i})};
  die unless $m eq 'Email';
  my $list=[];
  if($f eq 'list_filters'){
   die unless $p->{account}&&grep {$_ eq $p->{account}} @boxes;
   $list=read_filters($p->{account});
   if(-e '/lab/drop-during-read'){open my $f,'>','/lab/removed' or die;close $f;}
   if(-e '/lab/many'){
    open my $log,'>>','/lab/batches' or die;print $log "$n\n" if $i==0;
   }
  }elsif($f eq 'list_domain_forwarders'){
   push @$list,{dest=>'example.test',forward=>'elsewhere.test'} if -e '/lab/forwarded';
  }elsif($f eq 'list_forwarders'){
   die unless grep {$_ eq $p->{domain}} @domains;
  }else{die}
  push @items,{status=>1,errors=>undef,data=>$list};
 }
 pop @items if -e '/lab/short-batch';
 reply(\@items,1);
}
die unless $mod eq 'Email';
if($fn eq 'list_pops'){
 die unless $q->{skip_main} eq '1' && $q->{no_validate} eq '0';
 push @boxes,'outside@bob.test' if -e '/lab/foreign';
 reply([map {{email=>$_,suspended_login=>0,suspended_incoming=>-e '/lab/suspended'?1:0}} @boxes],1);
}
if($fn eq 'list_default_address'||$fn eq 'set_default_address'){
 open my $in,'<','/lab/defaults' or die;
 my %d;
 while(<$in>){chomp;my ($k,$v)=split /: /,$_,2;$d{$k}=$v}
 close $in;
 if($fn eq 'list_default_address'){
  die unless $q->{user} eq 'alice';
  my @result=map {{domain=>$_,defaultaddress=>$d{$_}}} grep {!defined $q->{domain} || $_ eq $q->{domain}} @domains;
  $result[0]{defaultaddress}='changed@outside.test' if -e '/lab/last-edit' && defined $q->{domain};
  push @result,{domain=>'bob.test',defaultaddress=>'other@bob.test'} if -e '/lab/foreign';
  reply(\@result,1);
 }
 my $key=$q->{domain};
 die unless grep {$_ eq $key} @domains;
 my %map=(fwd=>$q->{fwdemail},blackhole=>':blackhole:',fail=>':fail:'.($q->{failmsgs}?" $q->{failmsgs}":''),system=>'alice');
 die unless $map{$q->{fwdopt}};
 reply(undef,0) if -e '/lab/reject' || -e "/lab/refuse-$key";
 $d{$key}=$map{$q->{fwdopt}};
 open my $out,'>','/lab/defaults.next' or die;
 for my $k(sort keys %d){print $out "$k: $d{$k}\n"}
 close $out or die;chmod 0644,'/lab/defaults.next';rename '/lab/defaults.next','/lab/defaults' or die;
 record();
}
my $name=$q->{account}//'alice';
my $filters=read_filters($name);
if($fn eq 'list_filters'){
 reply([],1) if -e '/lab/ambiguous' && defined $q->{account};
 reply($filters,1);
}
my $key=$q->{filtername};
my ($current)=grep {$_->{filtername} eq $key} @$filters;
if($fn eq 'get_filter'){
 die unless $q->{account} && $current;
 delete $current->{enabled};
 reply($current,1);
}
if($fn eq 'delete_filter'){
 die unless $q->{account} && $current;
 @$filters=grep {$_->{filtername} ne $key} @$filters;
}elsif($fn eq 'store_filter'){
 die if $current||exists $q->{oldfiltername}||($name eq 'alice' && defined $q->{account});
 my $new={filtername=>$key,enabled=>1,rules=>[],actions=>[]};
 for(my $i=1;exists $q->{"part$i"};$i++){
  die unless exists $q->{"val$i"} && exists $q->{"match$i"};
  push @{$new->{rules}},{part=>$q->{"part$i"},match=>$q->{"match$i"},opt=>$q->{"opt$i"},val=>$q->{"val$i"}};
 }
 for(my $i=1;exists $q->{"action$i"};$i++){
  push @{$new->{actions}},{action=>$q->{"action$i"},dest=>$q->{"dest$i"}//''};
 }
 die unless @{$new->{rules}} && @{$new->{actions}};
 push @$filters,$new;
 @$filters=reverse @$filters if -e '/lab/reorder';
}else{die}
open my $out,'>',"/lab/$name.json" or die;print $out encode_json($filters);close $out or die;
open my $filter,'>',"/lab/$name.filter" or die;
print $filter "# Exim filter\n";
for my $f(@$filters){
 next unless $f->{enabled};
 print $filter "if ";
 for my $r(@{$f->{rules}}){
  print $filter "$r->{part} $r->{match} \"$r->{val}\"";
  print $filter " $r->{opt} " if $r->{opt};
 }
 print $filter "\nthen\n";
 for my $a(@{$f->{actions}}){
  if($a->{action} eq 'deliver'){print $filter "deliver \"$a->{dest}\"\n"}
  elsif($a->{action} eq 'save'&&$a->{dest} eq '/dev/null'){print $filter "seen finish\n"}
  elsif($a->{action} eq 'finish'){print $filter "finish\n"}
  else{die}
 }
 print $filter "endif\n";
}
close $filter or die;chmod 0644,"/lab/$name.filter";
record();
