#!/bin/bash
# Synthetic Linux home and package. All operations run via the local
# service socket, including replays and stale review requests.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob carol partner; do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/sh
set -eu
dest="$3/cpmove-$2/homedir/site"
mkdir -p "$dest/empty" "$dest/../etc/example.test" "$dest/../.cpanel"
echo saved >"$dest/../etc/example.test/quota"
echo saved >"$dest/../etc/example.test/shadow"
echo saved >"$dest/../etc/example.test/website.conf"
echo saved >"$dest/../.cpanel/email_accounts.json"
echo saved >"$dest/index.php"
echo missing >"$dest/new.txt"
echo same >"$dest/same.txt"
echo protected >"$dest/protected"
ln -s /etc/passwd "$dest/link"
chmod 0751 "$dest/empty"
mkdir -p "$dest/../transaction/z"
echo old >"$dest/../transaction/a"
mkdir "$dest/../odd"
echo break >"$dest/../odd/$(printf 'line\nbreak')"
echo slash >"$dest/../odd/back\\slash"
echo bytes >"$dest/../odd/$(printf '\341\361')"
echo old >"$dest/../transaction/z/b"
mkdir -p "$dest/../gone/private/deep"
echo picture >"$dest/../gone/private/deep/logo.png"
chmod 755 "$dest/../gone" "$dest/../gone/private/deep"
chmod 711 "$dest/../gone/private"
mkdir -p "$dest/../public_html/shop"
echo page >"$dest/../public_html/shop/index.html"
chmod 755 "$dest/../public_html/shop"
chmod 750 "$dest/../public_html"
mkdir -m 750 "$dest/../.htpasswds" "$dest/../public_html/closed"
echo page >"$dest/../public_html/closed/note.txt"
mkdir "$dest/../big"
head -c 2000000 /dev/urandom >"$dest/../big/one"
head -c 2000000 /dev/urandom >"$dest/../big/two"
SCRIPT
# cPanel's packager saves everything as root, so no backup knows the group of the
# web server.
mkdir /usr/local/cpanel/bin
cat >/usr/local/cpanel/bin/whmapi1 <<'PERL'
#!/usr/bin/perl
use strict;use JSON::PP;
my $r=decode_json(join "",<STDIN>);my $home="/home/".$r->{"cpanel.user"};
die unless join(" ",@ARGV) eq "--output=json --input=json uapi_cpanel" && $r->{"cpanel.function"} eq "domains_data" && !-e "/tmp/no-domains";
print encode_json({metadata=>{result=>1},data=>{uapi=>{status=>1,errors=>undef,data=>{main_domain=>{documentroot=>"$home/public_html"},addon_domains=>[],parked_domains=>["other.test"],sub_domains=>[{documentroot=>"$home/public_html/shop/live"}]}}}});
PERL
chmod 755 /usr/local/cpanel/scripts/pkgacct /usr/local/cpanel/bin/whmapi1
thebackup enrol alice /tmp/repo-alice --reseller
start_queue(){
 thebackup serve &
 pid=$!
 for i in $(seq 100); do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
start_queue
trap 'kill "$pid";wait "$pid"' EXIT
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
denied(){ if ctl "$1" "$2" >/dev/null 2>&1;then echo 'Unexpected access';exit 1;fi; }
value(){ printf '%s' "$status" | FIELD=$1 perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{$ENV{FIELD}} // ""'; }
waitjob(){
 for n in $(seq 200); do
  status=$(ctl alice '{"Action":"status","Account":"alice"}')
  current=$(value State)
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]]; then echo "got $current instead of $1";exit 1;fi
  sleep .25
 done
 exit 1
}
ctl root '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob Completed
point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
request(){ printf '{"Account":"alice","Action":"%s","ID":"%s","Path":"%s","Overwrite":%s}' "$1" "$2" "${3:-}" "${4:-false}"; }
policy(){ ctl root "$(printf '{"Account":"alice","Action":"policy","OriginalRestore":%s}' "$1")" >/dev/null; }
site=/home/alice/site
su -s /bin/sh alice -c 'mkdir ~/site; echo live >~/site/index.php; chmod 640 ~/site/index.php; echo same >~/site/same.txt; echo keep >~/site/other; ln -s /home/bob/other ~/site/protected'
su -s /bin/sh bob -c 'echo private >~/other'
denied alice "$(request previewFiles "$point" homedir/site)"
policy true
denied alice "$(request previewFiles "$point" homedir/etc/example.test/quota)"
denied root "$(request previewFiles "$point" homedir/.cpanel/email_accounts.json)"
su -s /bin/sh alice -c 'mkdir -p ~/etc/example.test; echo live >~/etc/example.test/quota; echo live >~/etc/example.test/shadow'
ctl alice "$(request previewFiles "$point" homedir/etc)" >/dev/null
waitjob Completed
preview=$(value ID)
review=$(ctl alice "$(request fileReview "$preview")")
[[ $review = *'"Skipped":1'* && $review != *shadow* && $review != *quota* && $review = *website.conf* ]]
ctl alice "$(request applyFiles "$preview" '' true)" >/dev/null
waitjob Partial
test "$(cat /home/alice/etc/example.test/quota)" = live
test "$(cat /home/alice/etc/example.test/shadow)" = live
test "$(cat /home/alice/etc/example.test/website.conf)" = saved
echo 'PASS: parent recovery skipped live mailbox credentials and quota while restoring a neighbouring file'
denied partner "$(request previewFiles "$point" homedir/site)"
denied bob "$(request previewFiles "$point" homedir/site)"
denied root "$(request previewFiles "$point" mysql)"
denied alice "$(request applyFiles "$point" homedir/site true)"
ctl alice "$(request previewFiles "$point" homedir/site)" >/dev/null
waitjob Completed
preview=$(value ID)
denied partner "$(request fileReview "$preview")"
denied bob "$(request applyFiles "$preview" '' true)"
review=$(ctl alice "$(request fileReview "$preview")")
for part in '"Create":1' '"Replace":1' '"Same":1' '"Skipped":2' 'site/index.php'; do [[ $review = *"$part"* ]];done
test "$(cat "$site/index.php")" = live
test ! -e "$site/new.txt"
policy false
denied alice "$(request fileReview "$preview")"
denied alice "$(request applyFiles "$preview")"
policy true
ctl alice "$(request applyFiles "$preview" homedir/bogus true)" >/dev/null
waitjob Partial
applied=$(value ID)
folder=$(value Result)
test "$(cat "$site/index.php")" = saved
test "$(stat -c '%U:%a' "$site/index.php")" = alice:640
test "$(cat "$site/new.txt")" = missing
test "$(cat "$site/other")" = keep
test "$(cat /home/bob/other)" = private
test "$(stat -c '%U:%a' "$site/empty")" = alice:751
test ! -L "$site/link"
test "$(cat "/home/alice/$folder/site/index.php")" = live
test "$(stat -c '%U:%a' "/home/alice/$folder")" = alice:700
denied alice "$(request applyFiles "$preview" '' true)"
denied partner "$(request undoFiles "$applied")"
kill "$pid";wait "$pid"
start_queue
ctl alice "$(request undoFiles "$applied")" >/dev/null
waitjob Completed
test "$(cat "$site/index.php")" = live
test ! -e "$site/new.txt"
test "$(cat "/home/alice/$folder/site/new.txt")" = missing
denied alice "$(request undoFiles "$applied")"
ctl alice "$(request previewFiles "$point" homedir/site/index.php)" >/dev/null
waitjob Completed
preview=$(value ID)
su -s /bin/sh alice -c 'echo later >~/site/index.php'
ctl alice "$(request applyFiles "$preview" '' true)" >/dev/null
waitjob Conflict
test "$(cat "$site/index.php")" = later
su -s /bin/sh alice -c 'mkdir -p ~/transaction/z; echo live >~/transaction/a; echo live >~/transaction/z/b;chmod 0555 ~/transaction/z'
ctl alice "$(request previewFiles "$point" homedir/transaction)" >/dev/null
waitjob Completed
preview=$(value ID)
before_change=$(stat -c %z /home/alice/transaction/a)
ctl alice "$(request applyFiles "$preview" '' true)" >/dev/null
waitjob Failed
test "$before_change" != "$(stat -c %z /home/alice/transaction/a)"
test "$(cat /home/alice/transaction/a)" = live
test "$(cat /home/alice/transaction/z/b)" = live
folder=$(value Result)
test "$(cat "/home/alice/$folder/transaction/a")" = old
echo 'PASS: failed second replacement rolled back the first exchange'
# Names with line breaks and backslashes come back one by one. Bytes that are
# no text come back with their folder, and the list says so.
ctl alice "$(request browse "$point" homedir/odd)"|perl -MJSON::PP -0777 -ne '
 my %n=map {$_->{Name}=>$_->{WholeFolder}?1:0} @{decode_json($_)->{Entries}};
 die unless keys %n==3 && !$n{"line\nbreak"} && !$n{"back\\slash"} && 1==grep {$_} values %n;'
ctl alice "$(request copy "$point" 'homedir/odd/line\nbreak')" >/dev/null
waitjob Completed
test "$(cat "/home/alice/$(value Result)/$(printf 'line\nbreak')")" = break
su -s /bin/sh alice -c 'mkdir ~/odd; echo live >"$HOME/odd/back\\slash"'
odd='/home/alice/odd/back\slash'
test "$(cat "$odd")" = live
ctl alice "$(request previewFiles "$point" 'homedir/odd/back\\slash')" >/dev/null
waitjob Completed
ctl alice "$(request applyFiles "$(value ID)" '' true)" >/dev/null
waitjob Completed
test "$(cat "$odd")" = slash
test "$(stat -c %U "$odd")" = alice
ctl alice "$(request undoFiles "$(value ID)")" >/dev/null
waitjob Completed
test "$(cat "$odd")" = live
# A file whose folders are gone brings them back with the rights they had, or a
# website could not show it.
ctl alice "$(request previewFiles "$point" homedir/gone/private/deep/logo.png)" >/dev/null
waitjob Completed
[[ $(ctl alice "$(request fileReview "$(value ID)")") = *'"Create":1'*'"Folders":3'* ]]
ctl alice "$(request applyFiles "$(value ID)")" >/dev/null
waitjob Completed
test "$(cat /home/alice/gone/private/deep/logo.png)" = picture
test "$(cd /home/alice;stat -c '%U:%a' gone gone/private gone/private/deep|xargs)" = 'alice:755 alice:711 alice:755'
echo 'PASS: missing folders above a restored file come back with their saved rights'
# cPanel closes the web folder for everybody but the web server. After a restore
# the website must open again, for the whole folder and for one file of it.
bring(){
 rm -rf /home/alice/public_html
 ctl alice "$(request previewFiles "$point" "$1")" >/dev/null
 waitjob Completed
 ctl alice "$(request applyFiles "$(value ID)")" >/dev/null
 waitjob "$2"
 test "$(cat /home/alice/public_html/shop/index.html)" = page
}
rights(){ (cd /home/alice;stat -c '%U:%G:%a' "$@"|xargs); }
bring homedir/public_html Completed
test "$(rights public_html)" = alice:alice:750
touch /var/cpanel/fileprotect
bring homedir/public_html/shop/index.html Completed
test "$(rights public_html public_html/shop)" = 'alice:nobody:750 alice:nobody:755'
bring homedir/public_html Completed
test "$(rights public_html public_html/shop public_html/closed)" = 'alice:nobody:750 alice:nobody:755 alice:alice:750'
ctl alice "$(request previewFiles "$point" homedir/.htpasswds)" >/dev/null
waitjob Completed
ctl alice "$(request applyFiles "$(value ID)")" >/dev/null
waitjob Completed
test "$(rights .htpasswds)" = alice:nobody:750
touch /tmp/no-domains
bring homedir/public_html Partial
[[ $(value Problem) = 'The files are back, but the web server cannot read their folder yet'* ]]
rm /tmp/no-domains
# A link in its place leads nowhere. Root must not follow it.
mkdir -m 700 /srv/private;chown alice:alice /srv/private
rm -rf /home/alice/public_html;ln -s /srv/private /home/alice/public_html
ctl alice "$(request previewFiles "$point" homedir/public_html)" >/dev/null
waitjob Completed
test "$(stat -c '%G' /srv/private)" = alice
rm /home/alice/public_html
echo 'PASS: a deleted web folder comes back readable for the web server'
denied alice "$(request copy "$point" 'homedir/odd/../../mysql')"
denied alice "$(request copy "$point" 'homedir/odd\u0000')"
ctl alice "$(request copy "$point" 'homedir/odd/\ufffd\ufffd')" >/dev/null
waitjob Failed
ctl alice "$(request copy "$point" homedir/odd)" >/dev/null
waitjob Completed
test "$(cat "/home/alice/$(value Result)/odd/$(printf '\341\361')")" = bytes
echo 'PASS: names with line breaks and backslashes restored one by one, other bytes with their folder'
# The home of carol has space for one of the two files.
chown carol:carol /home/carol
kill "$pid";wait "$pid"
thebackup enrol carol /tmp/repo-carol
start_queue
eval "$(declare -f waitjob|sed 's/alice/carol/g')"
ctl root '{"Action":"policy","Account":"carol","OriginalRestore":true}' >/dev/null
ctl root '{"Action":"backup","Account":"carol"}' >/dev/null
waitjob Completed
point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
ask(){ ctl carol "$(printf '{"Account":"carol","Action":"%s","ID":"%s","Path":"%s"}' "$1" "$2" "${3:-}")" >/dev/null; }
ask copy "$point" homedir/big
waitjob Failed
[[ $(value Problem) = *'no space left'* ]]
test -z "$(find /home/carol -name 'TheBackup-*')"
ask previewFiles "$point" homedir/big
waitjob Completed
ask applyFiles "$(value ID)"
waitjob Failed
[[ $(value Problem) = *'no space left'* ]]
test -z "$(find /home/carol -type f)"
ask undoFiles "$(value ID)"
waitjob Completed
ask previewFiles "$point" homedir/big/two
waitjob Completed
ask applyFiles "$(value ID)"
waitjob Completed
test "$(stat -c '%U:%s' /home/carol/big/two)" = carol:2000000
echo 'PASS: a full account gets a clear reason and no half finished copies'
echo 'PASS: file preview, owner opt-in, symlink exclusion, overwrite, restart, undo, replay and stale preview'
