#!/usr/bin/perl
# UAPI transport double for the isolated MySQL-family lab. Read privileges
# from the server on each call and exercise real GRANT and REVOKE statements.
use strict;
use warnings;
use JSON::PP;
die unless -e '/.dockerenv' && -e '/lab/isolated';
die unless join(" ",@ARGV) eq "--output=json --input=json uapi_cpanel";
my $p=decode_json(do { local $/; <STDIN> });
die unless $p->{'cpanel.user'} eq 'alice';
my $fn=$p->{'cpanel.function'};
my ($name,$user,$db)=@$p{qw(name user database)};
my $valid_db=qr/^alice_(live|sandbox|tb[a-f0-9]{12})$/;
my $valid_user=qr/^alice_(reader|writer|limited|empty|uncertain|t[a-f0-9]{14})$/;
my $data;
sub execute_sql {
 my ($sql)=@_;
 open my $cmd, '|-', '/usr/bin/mariadb','-uroot' or die;
 print $cmd "$sql;\n"; close $cmd or die;
}
sub rows {
 my ($sql)=@_;
 open my $cmd, '-|', '/usr/bin/mariadb','-uroot','-N','-B','-r','-e',$sql or die;
 my @result=<$cmd>; close $cmd or die;
 chomp @result; return @result;
}
sub members {
 my (%d,%users);
 for my $line(rows("SELECT REPLACE(Db,CHAR(92),''),User FROM mysql.db WHERE Host='localhost'")){
  my ($schema,$login)=split /\t/,$line;
  next unless $schema =~ $valid_db && $login =~ $valid_user;
  push @{$d{$schema}},$login;
  push @{$users{$login}},$schema;
 }
 return (\%d,\%users);
}
if ($p->{'cpanel.module'} eq 'Features'){
 die unless $fn eq 'has_feature' && $name eq 'mysql';
 $data=-e '/lab/disabled'?0:1;
}elsif($p->{'cpanel.module'} ne 'Mysql'){die}
elsif ($fn eq 'get_server_information'){
 $data={is_remote=>-e '/lab/remote'?1:0,host=>'localhost'};
}elsif ($fn eq 'get_restrictions'){
 $data={prefix=>"alice_",max_username_length=>32,max_database_name_length=>64};
}elsif ($fn eq 'list_databases'){
 my ($dbs)=members();
 $data=[map { +{database=>$_,users=>$dbs->{$_}//[],disk_usage=>8192} } grep { /$valid_db/ } rows("SHOW DATABASES")];
}elsif ($fn eq 'list_users'){
 my (undef,$users)=members();
 $data=[map { +{user=>$_,databases=>$users->{$_}//[]} } grep { /$valid_user/ } rows("SELECT User FROM mysql.user WHERE Host='localhost'")];
 if(-e '/lab/inconsistent'){push @{$data->[0]{databases}},'bob_live'}
}elsif ($fn eq 'create_database'){
 die unless $name =~ /^alice_tb[a-f0-9]{12}$/;
 execute_sql("CREATE DATABASE `$name`");
}elsif ($fn eq 'create_user'){
 die unless $name =~ $valid_user && $p->{password} =~ /^Tb8![a-f0-9]{32}$/;
 execute_sql("CREATE USER '$name'\@'localhost' IDENTIFIED BY '$p->{password}'");
 die if -e '/lab/ambiguous-create';
}elsif($fn eq 'delete_user'){
 die unless $name =~ /^alice_t[a-f0-9]{14}$/;
 execute_sql("DROP USER '$name'\@'localhost'");
}elsif ($fn eq 'get_privileges_on_database'){
 die unless $db =~ $valid_db && $user =~ $valid_user;
 $data=[rows("SELECT PRIVILEGE_TYPE FROM information_schema.SCHEMA_PRIVILEGES WHERE REPLACE(TABLE_SCHEMA,CHAR(92),'')='$db' AND GRANTEE=CONCAT(QUOTE('$user'),'\@',QUOTE('localhost'))")];
 if(-e '/lab/invalid-grant'){push @$data,'GRANT OPTION'}
}elsif ($fn eq 'set_privileges_on_database'||$fn eq 'revoke_access_to_database'){
 die unless $db =~ $valid_db && $user =~ $valid_user;
 my ($dbs,$users)=members();
 die if -e '/lab/reject-second' && $db eq 'alice_sandbox';
 my $pattern=$db; $pattern=~s/_/\\_/g;
 if(grep {$_ eq $db} @{$users->{$user}//[]}){execute_sql("REVOKE ALL PRIVILEGES ON `$pattern`.* FROM '$user'\@'localhost'")}
 if($fn eq 'set_privileges_on_database'){
  my $rights=$p->{privileges};
  die unless $rights=~/^(SELECT|INSERT|DELETE|UPDATE)(,(SELECT|INSERT|DELETE|UPDATE))*$/ || $rights eq 'ALTER,CREATE,CREATE TEMPORARY TABLES,DELETE,DROP,INDEX,INSERT,LOCK TABLES,REFERENCES,SELECT,UPDATE';
  execute_sql("GRANT $rights ON `$pattern`.* TO '$user'\@'localhost'");
 }
 die if -e '/lab/lost-ack';
}else{die}
print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>1,errors=>undef,data=>$data}}});
