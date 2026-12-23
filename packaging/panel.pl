#!/usr/local/cpanel/3rdparty/bin/perl
use strict;
use warnings;
my $who = getpwuid($>);
die "Invalid panel session" unless defined($who) && defined($ENV{REMOTE_USER}) && $who eq $ENV{REMOTE_USER};
die "Invalid account session" if $> == 0 && $0 =~ /index\.live\.pl$/;
exec { '/usr/local/thebackup/thebackup' } '/usr/local/thebackup/thebackup', 'panel' or die "Service unavailable";
