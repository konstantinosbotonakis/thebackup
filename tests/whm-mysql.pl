#!/usr/bin/perl
# Disposable container double for WHM's transport. All grants, accounts,
# tables and rows use the live MariaDB engine inside the container.
use strict;
use warnings;
use JSON::PP;
die unless -e '/.dockerenv' && -e '/tmp/thebackup-sql-lab';
die unless join(" ",@ARGV) eq "--output=json --input=json uapi_cpanel";
my $p=decode_json(do { local $/; <STDIN> });
die unless $p->{'cpanel.user'} eq 'alice';
my $fn=$p->{'cpanel.function'};
# A plan without room for another database.
my $full=-e '/tmp/thebackup-sql-full';
if ($p->{'cpanel.module'} eq 'StatsBar'){
 die unless $fn eq 'get_stats' && $p->{display} eq 'mysqldatabases';
 print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>1,errors=>undef,data=>[{id=>'mysqldatabases',_maxed=>$full ? '1' : '0'}]}}});
 exit;
}
# The database server does not answer, and the plan includes databases.
if (-e '/tmp/thebackup-sql-unlisted' && ($fn eq 'list_databases' || $p->{'cpanel.module'} eq 'Features')){
 print encode_json({metadata=>{result=>1},data=>{uapi=>$fn eq 'has_feature' ? {status=>1,errors=>undef,data=>1} : {status=>0,errors=>['No connection'],data=>undef}}});
 exit;
}
die unless $p->{'cpanel.module'} eq 'Mysql';
if ($full && $fn eq 'create_database'){
 print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>0,errors=>['You have reached your maximum allotment of databases (3).'],data=>undef}}});
 exit;
}
my ($name,$login,$db)=@$p{qw(name user database)};
my $valid_db=qr/^alice_tb[a-f0-9]{12}$/;
my $valid_user=qr/^alice_t[a-f0-9]{14}$/;
my $data;
sub execute_sql {
 my ($sql)=@_;
 open my $cmd, '|-', '/usr/bin/mariadb','-uroot' or die;
 print $cmd "$sql;\n"; close $cmd or die;
}
sub rows {
 my ($sql)=@_;
 open my $cmd, '-|', '/usr/bin/mariadb','-uroot','-N','-B','-e',$sql or die;
 my @result=<$cmd>; close $cmd or die;
 chomp @result; return @result;
}
if ($fn eq 'get_restrictions'){
 $data={prefix=>"alice_",max_username_length=>32,max_database_name_length=>64};
}elsif ($fn eq 'list_databases'){
 $data=[map { +{database=>$_} } grep { /^alice_/ } rows("SHOW DATABASES")];
}elsif ($fn eq 'create_database'){
 die unless $name =~ $valid_db;
 execute_sql("CREATE DATABASE `$name`");
}elsif ($fn eq 'create_user'){
 die unless $name =~ $valid_user && $p->{password} =~ /^Tb8![a-f0-9]{32}$/;
 execute_sql("CREATE USER '$name'\@'localhost' IDENTIFIED BY '$p->{password}'");
}elsif ($fn eq 'set_privileges_on_database'){
 die unless $db =~ $valid_db && $login =~ $valid_user;
 die unless $p->{privileges} eq 'ALTER,CREATE,CREATE TEMPORARY TABLES,DELETE,DROP,INDEX,INSERT,LOCK TABLES,REFERENCES,SELECT,UPDATE';
 execute_sql("GRANT $p->{privileges} ON `$db`.* TO '$login'\@'localhost'");
}elsif ($fn eq 'list_users'){
 my @users;
 for my $u (rows("SELECT User FROM mysql.user WHERE Host='localhost'")){
  next unless $u =~ $valid_user;
  push @users,{user=>$u,databases=>[rows("SELECT Db FROM mysql.db WHERE User='$u'")]};
 }
 $data=\@users;
 }elsif ($fn eq 'set_password'){
 die unless $login =~ $valid_user && $p->{password} =~ /^Tb8![a-f0-9]{32}$/;
 execute_sql("ALTER USER '$login'\@'localhost' IDENTIFIED BY '$p->{password}'");
}elsif ($fn eq 'delete_user'){
 die unless $name =~ $valid_user;
 execute_sql("DROP USER '$name'\@'localhost'");
}else{die}
print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>1,errors=>undef,data=>$data}}});
