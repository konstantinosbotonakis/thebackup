#!/usr/bin/perl
# UAPI bridge for the isolated passwd-file Dovecot fixture. All listeners
# are disabled. The Dovecot quota plugin reads the real userdb settings.
use strict;
use warnings;
use JSON::PP;
die unless -e '/.dockerenv' && join(' ',@ARGV) eq '--output=json --input=json uapi_cpanel';
my $p=decode_json(do { local $/; <STDIN> });
my ($module,$fn)=@$p{'cpanel.module','cpanel.function'};
die unless $p->{'cpanel.user'} eq 'alice';
sub reply {
 my ($data,$status)=@_;
 print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>$status,errors=>$status?undef:['rejected'],data=>$data}}});
 exit;
}
if ($module eq 'DomainInfo' && $fn eq 'list_domains') {
 reply({main_domain=>'example.test'},1);
}
if ($module eq 'Features' && $fn eq 'has_feature') {
 die unless $p->{name} eq 'popaccts';
 reply(undef,-e '/lab/disabled'?0:1);
}
die unless $module eq 'Email';
reply(-e '/lab/limited'?4:4294967296,1) if $fn eq 'get_max_email_quota_mib';
my $path='/etc/dovecot/users';
open my $f,'<',$path or die;
my @lines=<$f>;
close $f;
my @rows;
for (@lines) {
 my ($email)=split /:/;
 my ($name,$domain)=split /@/,$email;
 next if $name eq 'receipts' && -e '/lab/hide';
 next if $name eq 'other' && $fn ne 'list_pops';
 my ($quota)=/userdb_quota_storage_size=(\d+)M/;
 push @rows,{email=>$email,domain=>$domain,user=>$name,_diskquota=>($quota||0)*1048576,
  _diskused=>-e '/lab/full'?35*1048576:512,suspended_login=>0,suspended_outgoing=>0,
  suspended_incoming=>0,hold_outgoing=>($name eq 'shop' && -e '/lab/hold'?1:0)};
}
if ($fn eq 'list_pops') {
 die unless $p->{skip_main}==1;
 push @rows,{email=>'suspended@example.test',suspended_login=>1};
 reply(\@rows,1);
}
if ($fn eq 'list_pops_with_disk') {
 die unless $p->{get_restrictions} eq '1' && $p->{infinitylang} eq '0' && $p->{no_disk} eq '0';
 push @rows,{email=>'suspended@example.test',user=>'suspended',domain=>'example.test',_diskquota=>0,
  _diskused=>0,suspended_login=>1,suspended_incoming=>1,suspended_outgoing=>1,hold_outgoing=>0} unless -e '/lab/missing';
 delete $rows[0]{suspended_login} if -e '/lab/incomplete';
 unshift @rows,{email=>'Main Account'};
 reply(\@rows,1);
}
die unless $p->{domain} eq 'example.test' && $p->{quota}=~/^\d+$/;
reply(undef,0) if -e '/lab/reject';
if ($fn eq 'add_pop') {
 die unless $p->{email} eq 'receipts' && $p->{quota}==16 && $p->{send_welcome_email} eq '0' && $p->{skip_update_db} eq '0';
 die unless length($p->{password})>=36 && !exists $p->{password_hash};
 die if grep {/^receipts\@/} @lines;
 my ($uid,$gid)=(getpwnam('alice'))[2,3];
 my $home='/home/alice/mail/example.test/receipts';
 mkdir $home,0700 or die;
 chown $uid,$gid,$home or die;
 my $extra=-e '/lab/mdbox' ? 'userdb_mail_driver=mdbox userdb_mailbox_list_layout=fs' : '';
 push @lines,join(':','receipts@example.test','',$uid,$gid,'',$home,'',"$extra userdb_quota_storage_size=16M\n");
} elsif ($fn eq 'edit_pop_quota') {
 die unless $p->{email} eq 'shop' && !exists $p->{password} && !exists $p->{password_hash};
 my $quota=(-e '/lab/clamp'?6:$p->{quota}).'M';
 for (@lines) { s/userdb_quota_storage_size=\d+M/userdb_quota_storage_size=$quota/ if /^shop\@/; }
} else {die}
open my $out,'>',$path or die;
print $out @lines;
close $out or die;
system('/usr/bin/doveadm','reload')==0 or die;
select undef,undef,undef,0.3;
reply(undef,-e '/lab/lost-ack'?0:1);
