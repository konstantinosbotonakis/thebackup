#!/usr/bin/perl
# Synthetic UAPI endpoint. Only accepts the known account, zone and record
# types in tests/dns.sh. BIND validates the actual file before each write.
use strict;
use warnings;
use JSON::PP;
use MIME::Base64 qw(encode_base64);
die unless -e '/.dockerenv' && join(' ',@ARGV) eq '--output=json --input=json uapi_cpanel';
my $input=decode_json(do { local $/; <STDIN> });
# WHM refuses the whole call when a value is a list or an object.
if(grep {ref} values %$input){print encode_json({metadata=>{result=>0,reason=>'API failure: uapi_cpanel does not support nested data structures'}});exit}
sub reply {
 my ($data,$status)=@_;
 print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>$status,errors=>$status?undef:['rejected'],data=>$data}}});
 exit;
}
die unless $input->{'cpanel.user'} eq 'alice';
my $fn=$input->{'cpanel.function'};
if ($input->{'cpanel.module'} eq 'DomainInfo') {
 die unless $fn eq 'list_domains' && $input->{hide_temporary_domains} eq '1';
 reply({main_domain=>(-e '/tmp/reassigned'?'elsewhere.test':'example.test'),addon_domains=>['addon.test'],parked_domains=>[],sub_domains=>[]},1);
}
if ($input->{'cpanel.module'} eq 'Features') {
 die unless $fn eq 'has_feature' && $input->{name} eq 'zoneedit';
 reply(-e '/tmp/no-zoneedit'?0:1,1);
}
die unless $input->{'cpanel.module'} eq 'DNS' && $input->{zone} eq 'example.test';
my $path='/tmp/example.test.db';
open my $f,'<',$path or die;
my @lines=<$f>;
close $f;
my @rows;
my $serial;
for my $i (0..$#lines) {
 my $line=$lines[$i];
 chomp $line;
 if ($line=~/^([;\$])/) {push @rows,{type=>$1 eq ';'?'comment':'control',line_index=>$i,text_b64=>encode_base64($line,'')};next}
 my ($name,$ttl,$class,$type,$data)=split / /,$line,5;
 die unless $class eq 'IN';
 my @fields=$type eq 'TXT' ? $data=~/"([^"]*)"/g : split(/ /,$data);
 s/\\(\d{3})/chr $1/ge for @fields;
 $serial=$fields[2] if $type eq 'SOA';
 # Like cPanel: the zone itself with its full name, everything below it short.
 $name=~s/(?<=.)\.example\.test\.$//;
 push @rows,{type=>'record',dname_raw=>$name,dname_b64=>encode_base64($name,''),record_type=>$type,ttl=>0+$ttl,line_index=>$i,data_b64=>[map {encode_base64($_,'')} @fields]};
}
if ($fn eq 'parse_zone') {
 reply(\@rows,1);
}
die unless $fn eq 'mass_edit_zone';
# cPanel checks the hosting plan before a change, but not before it shows a zone.
if(-e '/tmp/no-zoneedit'){print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>0,errors=>['You do not have the feature “simplezoneedit”, “zoneedit”, or “changemx”.'],data=>undef}}});exit}
reply(undef,0) unless $serial && $input->{serial} eq $serial;
open my $log,'>>','/tmp/writes' or die;
print $log "$serial\n";
close $log;
my $new=$serial+1;
$lines[0]=~s/\b$serial\b/$new/ or die;
sub several{my ($name)=@_;map {$input->{$_}} sort grep {/^\Q$name\E(-\d+)?$/} keys %$input}
for my $i (several('remove')) {
 die unless defined $lines[$i] && $lines[$i]=~/ IN (A|AAAA|TXT|MX|CNAME) /;
 splice @lines,$i,1;
}
for my $item (several('add')) {
 my $rr=decode_json($item);
 my ($name,$type,$ttl,$data)=@$rr{qw(dname record_type ttl data)};
 die if exists $rr->{line_index} || $name!~/(^|\.)example\.test\.$/ || $type!~/^(A|AAAA|MX|TXT|CNAME)$/;
 my @values=map {$type eq 'TXT' ? qq("$_") : $_} @$data;
 push @lines,join(" ",$name,$ttl,"IN",$type,@values)."\n";
}
push @lines,"drift.example.test. 900 IN A 192.0.2.255\n" if -e '/tmp/drift';
open my $out,'>',"$path.next" or die;
print $out @lines;
close $out or die;
system('/usr/bin/named-checkzone','-q','example.test',"$path.next")==0 or die;
rename "$path.next",$path or die;
exit 1 if -e '/tmp/lost-ack';
reply({new_serial=>$new},1);
