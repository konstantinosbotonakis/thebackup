#!/usr/bin/perl
# Synthetic UAPI for the two local nginx virtual hosts in tests/ssl.sh.
use strict;
use warnings;
use JSON::PP;
die unless -e '/.dockerenv' && join(' ',@ARGV) eq '--output=json --input=json uapi_cpanel';
my $input=decode_json(do { local $/; <STDIN> });
# WHM refuses the whole call when a value is a list or an object.
if(grep {ref} values %$input){print encode_json({metadata=>{result=>0,reason=>'API failure: uapi_cpanel does not support nested data structures'}});exit}
my $module=$input->{'cpanel.module'};
my $fn=$input->{'cpanel.function'};
die unless $input->{'cpanel.user'} eq 'alice';
sub reply {
 my ($data,$status)=@_;
 print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>$status,errors=>$status?undef:['rejected'],data=>$data}}});
 exit;
}
sub readfile {
 open my $f,'<',$_[0] or die;
 local $/;
 return <$f>;
}
sub save {
 open my $f,'>',$_[0] or die;
 print $f $_[1];
 close $f or die;
}
my $d='example.test';
if ($module eq 'Features'){
 die unless $fn eq 'has_feature' && $input->{name} eq 'sslinstall';
 reply(-e '/tmp/disabled'?0:1,1);
}
if ($module eq 'DomainInfo'){
 die unless $fn eq 'list_domains' && $input->{hide_temporary_domains} eq '1';
 reply({main_domain=>(-e '/tmp/reassigned'?'elsewhere.test':$d),addon_domains=>[],parked_domains=>[],sub_domains=>[]},1);
}
if ($module eq 'WebVhosts'){
 die unless $fn eq 'list_ssl_capable_domains' && $input->{hide_temporary_domains} eq '1';
 my @names=map {+{domain=>$_,vhost_name=>$d,is_proxy=>0}} ($d,"www.$d");
 push @names,{domain=>"cpanel.$d",vhost_name=>$d,is_proxy=>1};
 push @names,{domain=>"extra.$d",vhost_name=>$d,is_proxy=>0} if -e '/tmp/alias';
 reply(\@names,1);
}
die unless $module eq 'SSL';
if ($fn eq 'installed_hosts'){
 my $crt=readfile('/lab/live.crt');
 reply([{servername=>$d,certificate_text=>$crt,certificate=>{is_autossl=>0},ip=>'127.0.0.1',fqdns=>[$d,"www.$d","cpanel.$d"]}],1);
}
die unless $fn eq 'install_ssl' && $input->{domain} eq $d;
die if -e '/tmp/reassigned' || -e '/tmp/alias';
my $which;
for my $name (qw(old saved alternate)) {
 if ($input->{cert} eq readfile("/lab/$name.crt")) {$which=$name;last}
}
die unless $which;
my $key=readfile("/lab/$which.key");
if ($which eq 'old') {die if exists $input->{key}}
else {die unless $input->{key} eq $key}
die unless $input->{cabundle} eq readfile('/lab/intermediate.crt');
open my $log,'>>','/tmp/installs' or die;
print $log "$which\n";
close $log;
reply(undef,0) if -e '/tmp/reject';
save('/lab/live.crt',$input->{cert});
save('/lab/live.chain',$input->{cert}.$input->{cabundle});
save('/lab/live.key',$key);
if (!-e '/tmp/no-reload'){
 system('/usr/sbin/nginx','-t','-q','-c','/lab/nginx.conf')==0 or die;
 system('/usr/sbin/nginx','-s','reload','-c','/lab/nginx.conf')==0 or die;
}
exit 1 if -e '/tmp/no-ack';
reply({domain=>$d,user=>'alice',working_domains=>[$d,"www.$d"],warning_domains=>[]},1);
