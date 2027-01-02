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
# The real one answers null for the bytes of a mailbox without a limit.
sub limit { my $mb=shift; return $mb?(_diskquota=>$mb*1048576,diskquota=>"$mb.00"):(_diskquota=>undef,diskquota=>'unlimited') }
if ($module eq 'DomainInfo' && $fn eq 'list_domains') {
 reply({main_domain=>'example.test'},1);
}
if ($module eq 'Features' && $fn eq 'has_feature') {
 die unless $p->{name} eq 'popaccts';
 reply(-e '/lab/disabled'?0:1,1);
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
 push @rows,{email=>$email,domain=>$domain,user=>$name,limit($quota),
  _diskused=>-e '/lab/full'?35*1048576:-e '/lab/crowded'?10*1048576:512,
  # For a new mailbox the real one does not know this yet.
  suspended_login=>-e "/lab/$name.suspend_login"?1:$name eq 'receipts'?undef:0,
  suspended_outgoing=>-e "/lab/$name.suspend_outgoing"?1:0,
  suspended_incoming=>-e "/lab/$name.suspend_incoming"?1:0,
  hold_outgoing=>(-e "/lab/$name.hold_outgoing" || $name eq 'shop' && -e '/lab/hold'?1:0)};
}
if ($fn eq 'list_pops') {
 die unless $p->{skip_main}==1;
 push @rows,{email=>'suspended@example.test',suspended_login=>1};
 reply(\@rows,1);
}
if ($fn eq 'list_pops_with_disk') {
 die unless $p->{get_restrictions} eq '1' && $p->{infinitylang} eq '0' && $p->{no_disk} eq '0';
 push @rows,{email=>'suspended@example.test',user=>'suspended',domain=>'example.test',limit(),
  _diskused=>0,suspended_login=>1,suspended_incoming=>1,suspended_outgoing=>1,hold_outgoing=>0} unless -e '/lab/missing';
 if (-e '/lab/page') {
  my $n=-e '/lab/large'?9997:120;
  for my $i (1..$n) {
   my $name=sprintf("team%03d",$i);
   push @rows,{email=>$name.'@example.test',user=>$name,domain=>'example.test',_diskquota=>1048576,
    _diskused=>0,suspended_login=>1,suspended_incoming=>0,suspended_outgoing=>0,hold_outgoing=>0};
  }
 }
 delete $rows[0]{suspended_login} if -e '/lab/incomplete';
 unshift @rows,{email=>'Main Account'};
 reply(\@rows,1);
}
sub deferred {
 open my $cmd, '-|', '/usr/sbin/exim','-bt','suspended@example.test' or die;
 my $route=<$cmd>;
 close $cmd;
 die unless $?==256 && $route=~/TheBackup delivery check/;
}
if ($fn=~/^(suspend_login|suspend_incoming|suspend_outgoing|hold_outgoing)$/){
 die unless $p->{email}=~/^(suspended|shop|receipts)\@example\.test$/;
 my $user=$1;
 die unless grep {$_->{email} eq $p->{email}} @rows;
 die if -e "/lab/$user.$fn" || $fn eq "suspend_outgoing" && -e "/lab/$user.hold_outgoing";
 deferred() if $fn eq 'suspend_incoming' && $user eq 'suspended';
 open my $log,'>>','/lab/operations' or die;
 print $log "$user $fn\n";
 close $log;
 reply(undef,0) if -e "/lab/reject-$fn";
 unless(-e "/lab/ignore-$fn"){
  open my $flag,'>',"/lab/$user.$fn" or die;
  close $flag;
 }
 reply(undef,-e "/lab/lost-$fn"?0:1);
}
die unless $p->{domain} eq 'example.test' && $p->{quota}=~/^\d+$/;
reply(undef,0) if -e '/lab/reject';
if ($fn eq 'add_pop') {
 my $user=$p->{email};
 die unless $p->{send_welcome_email} eq '0' && $p->{skip_update_db} eq '0';
 if ($user eq 'suspended') {
  die unless -e '/lab/missing' && $p->{quota}==0;
  deferred();
  open my $log,'>>','/lab/operations' or die;
  print $log "$user add_pop\n";close $log;
 }else{die unless $user eq 'receipts' && $p->{quota}==16}
 die unless length($p->{password})>=36 && !exists $p->{password_hash};
 die if grep {/^\Q$user\E\@/} @lines;
 my ($uid,$gid)=(getpwnam('alice'))[2,3];
 my $home="/home/alice/mail/example.test/$user";
 mkdir $home,0700 or die;
 chown $uid,$gid,$home or die;
 my $extra=-e '/lab/mdbox' ? 'userdb_mail_driver=mdbox userdb_mailbox_list_layout=fs' : '';
 $extra.=" userdb_quota_storage_size=16M" if $p->{quota};
 push @lines,join(':',$user.'@example.test','',$uid,$gid,'',$home,'',"$extra\n");
} elsif ($fn eq 'edit_pop_quota') {
 die unless $p->{email} eq 'shop' && !exists $p->{password} && !exists $p->{password_hash};
 my $quota=(-e '/lab/clamp'?6:$p->{quota}).'M';
 for (@lines) { s/userdb_quota_storage_size=\d+M/userdb_quota_storage_size=$quota/ if /^shop\@/; }
} else {die}
open my $out,'>',$path or die;
print $out @lines;
close $out or die;
# The real one does not reload Dovecot for a new mailbox, but needs it at once.
# The password file of this lab is read again after up to a second.
if($fn eq 'add_pop'){
 my $known="user $p->{email}\@example.test >/dev/null 2>&1";
 for(1..30){last unless system("/usr/bin/doveadm.real $known");select undef,undef,undef,0.1}
 die if system("/usr/bin/doveadm $known");
}else{
 system('/usr/bin/doveadm','reload')==0 or die;
 select undef,undef,undef,0.3;
}
reply(undef,-e '/lab/lost-ack'?0:1);
