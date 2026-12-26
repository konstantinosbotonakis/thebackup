#!/bin/sh
# Exercise real Linux UID boundaries with a synthetic cpmove producer.
set -eu
test -f /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/scripts /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner stranger; do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/sh
set -eu
test "$1" = --incremental
dest="$3/cpmove-$2"
mkdir -p "$dest/homedir/site" "$dest/mysql"
echo "File for $2" >"$dest/homedir/site/index.php"
echo "Private config" >"$dest/mysql/db.sql"
ln -s ../mysql "$dest/homedir/link"
SCRIPT
rm -f /usr/sbin/sendmail
cat >/usr/sbin/sendmail <<'SCRIPT'
#!/bin/sh
cat >/tmp/captured-message
SCRIPT
chmod 755 /usr/sbin/sendmail /usr/local/cpanel/scripts/pkgacct
thebackup enrol alice /tmp/repo-alice --reseller
echo '{"archive":"/srv/archives"}' > /etc/thebackup/destinations
chmod 600 /etc/thebackup/destinations
mkdir -p /srv/reports
echo "server file" >/srv/reports/totals
ln -s /srv/reports /srv/link
if thebackup enrol-directory bad /srv/link /tmp/dirrepo 2>/dev/null; then exit 1;fi
thebackup enrol-directory reports /srv/reports /tmp/dirrepo
thebackup add-copy reports mirror /tmp/report-copy
if thebackup add-copy reports mirror /tmp/repeated 2>/dev/null; then exit 1;fi
thebackup serve &
pid=$!
trap 'kill "$pid"; wait "$pid"' EXIT
for n in $(seq 100); do test ! -S /run/thebackup/panel.sock || break; sleep .1; done
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
expect_denied(){ if ctl "$1" "$2" >/dev/null 2>&1; then echo 'UNEXPECTED GRANT'; exit 1;fi; }
waitjob(){
 for n in $(seq 150); do
  result=$(ctl alice '{"Action":"status","Account":"alice"}')
  latest=$(printf %s "$result" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  case "$latest" in
   Failed) echo 'Job failed';exit 1;;
   Running|Queued) sleep 1;;
   Completed|Partial) return;;
   *) exit 1;;
  esac
 done
 exit 1
}
ctl alice '{"Action":"list"}' | grep -q '"Role":"Account"'
ctl partner '{"Action":"list"}' | grep -q '"Role":"Reseller"'
expect_denied alice '{"Action":"discover"}'
expect_denied partner '{"Action":"enrol","Account":"bob","Destination":"archive"}'
expect_denied root '{"Action":"enrol","Account":"bob","Destination":"/tmp/untrusted"}'
ctl root '{"Action":"discover"}' | grep -q '"Name":"bob"'
ctl root '{"Action":"enrol","Account":"bob","Destination":"archive"}' >/dev/null
test -e /srv/archives/bob/config
ctl root '{"Action":"list"}' | grep -q '"Name":"bob"'
echo 'PASS: WHM discovery and account enrolment without restarting the service'
expect_denied alice '{"Action":"status","Account":"reports"}'
expect_denied partner '{"Action":"status","Account":"reports"}'
ctl root '{"Action":"batchBackup","Targets":["reports","bob"]}' | grep -q '"Queued":true'
expect_denied stranger '{"Action":"list"}'
expect_denied partner '{"Action":"status","Account":"bob"}'
expect_denied alice '{"Action":"status","Account":"bob"}'
expect_denied partner '{"Action":"policy","Account":"alice","OnDemand":true}'
expect_denied alice '{"Action":"backup","Account":"alice"}'
ctl root '{"Action":"policy","Account":"alice","OnDemand":true,"AlertEmail":"ops@example.invalid"}' >/dev/null
ctl alice '{"Action":"backup","Account":"alice"}' >/dev/null
waitjob
expect_denied alice '{"Action":"backup","Account":"alice"}'
point=$(printf %s "$result" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
test "${#point}" = 64
request(){ printf '{"Account":"alice","Action":"%s","ID":"%s","Path":"%s"}' "$1" "$point" "$2"; }
expect_denied bob "$(request browse homedir)"
expect_denied alice "$(request browse mysql)"
expect_denied partner "$(request browse mysql)"
expect_denied alice "$(request download mysql/db.sql)"
expect_denied root "$(request copy mysql/db.sql)"
ctl root "$(request browse mysql)" | grep -q db.sql
expect_denied alice "$(request browse homedir/link)"
expect_denied alice "$(request browse homedir/link/db.sql)"
ctl root "$(request download mysql/db.sql)" >/dev/null
waitjob
adminfile=$(printf %s "$result" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}')
if printf %s "$result" | grep -q db.sql; then exit 1;fi
adminfetch=$(printf '{"Action":"fetch","Account":"alice","ID":"%s"}' "$adminfile")
expect_denied alice "$adminfetch"
ctl root "$adminfetch" | grep -q 'Private config'
ctl alice "$(request browse homedir/site)" | grep -q index.php
ctl alice "$(request copy homedir/site)" >/dev/null
waitjob
grep -q 'File for alice' /home/alice/TheBackup-*/site/index.php
test "$(stat -c %U /home/alice/TheBackup-*/site/index.php)" = alice
ctl alice "$(request copy homedir)" >/dev/null
waitjob
printf %s "$result" | grep -q '"State":"Partial"'
test ! -L /home/alice/TheBackup-*/homedir/link
grep -q 'To: ops@example.invalid' /tmp/captured-message
if grep -Eq 'homedir|/tmp/repo-alice|db.sql' /tmp/captured-message; then exit 1;fi
if printf %s "$result" | grep -q 'ops@example.invalid'; then exit 1;fi
echo 'PASS: offline mail capture and recipient privacy'
grep -q 'File for alice' /home/alice/TheBackup-*/homedir/site/index.php
ctl alice "$(request download homedir/site/index.php)" >/dev/null
waitjob
id=$(printf %s "$result" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}')
fetch=$(printf '{"Action":"fetch","Account":"alice","ID":"%s"}' "$id")
expect_denied partner "$fetch"
ctl alice "$fetch" | grep -q 'File for alice'
if thebackup restore-missing alice "$point" --confirm-new-account 2>/dev/null; then exit 1;fi
out=$(thebackup recover alice "$point")
grep -q 'Private config' "$out/mysql/db.sql"
test "$(stat -c %U "$out")" = root
for user in alice partner root; do
 su -s /bin/sh "$user" -c "REMOTE_USER=$user REQUEST_METHOD=GET QUERY_STRING=view=panel SERVER_PROTOCOL=HTTP/1.1 HTTP_HOST=lab.example perl /packaging/panel.pl" > /tmp/page
 grep -qi 'Content-Security-Policy:' /tmp/page
 grep -q '<html lang="en">' /tmp/page
 grep -q 'serviceTexts = {};' /tmp/page
 grep -q '<title>TheBackup' /tmp/page
 grep -Fq "<footer class=\"wrap\"><span>TheBackup $(thebackup version)</span></footer>" /tmp/page
done
view(){ REMOTE_USER=root REQUEST_METHOD=GET QUERY_STRING="$1" SERVER_PROTOCOL=HTTP/1.1 HTTP_HOST=lab.example perl /packaging/panel.pl;}
view 'view=panel&lang=en' >/tmp/page
grep -q '<html lang="en">' /tmp/page
view 'view=panel&lang=el' >/tmp/page
grep -q '<html lang="el">' /tmp/page
if grep -q 'serviceTexts = {};' /tmp/page;then exit 1;fi
payload='{"Action":"list"}'
printf %s "$payload" | su -s /bin/sh alice -c "REMOTE_USER=alice REQUEST_METHOD=POST SERVER_PROTOCOL=HTTP/1.1 HTTP_HOST=lab.example HTTPS=on HTTP_ORIGIN=https://lab.example HTTP_X_THEBACKUP=1 CONTENT_LENGTH=${#payload} CONTENT_TYPE=application/json perl /packaging/panel.pl" > /tmp/response
grep -q '"Role":"Account"' /tmp/response
if grep -q '"Name":"bob"' /tmp/response; then exit 1;fi
if su -s /bin/sh alice -c 'REMOTE_USER=root perl /packaging/panel.pl' 2>/dev/null; then exit 1; fi
# WHM draws the header and menu around a frame that loads the panel. These
# modules record the calls. They do not reproduce the WHM templates.
mkdir -p /usr/local/cpanel/Whostmgr /usr/local/cpanel/Cpanel
cat >/usr/local/cpanel/Whostmgr/ACLS.pm <<'PM'
package Whostmgr::ACLS;
our $ready = 0;
sub init_acls { $ready = 1 }
1;
PM
cat >/usr/local/cpanel/Whostmgr/HTMLInterface.pm <<'PM'
package Whostmgr::HTMLInterface;
sub defheader { die "access list not loaded" unless $Whostmgr::ACLS::ready; print "[whm header $_[0] $_[2] $_[7]]\n" }
sub deffooter { print "[whm footer $_[3]]\n" }
1;
PM
cat >/usr/local/cpanel/Cpanel/LiveAPI.pm <<'PM'
package Cpanel::LiveAPI;
sub new { bless {} }
sub header { "[cpanel header $_[1]]\n" }
sub footer { "[cpanel footer]\n" }
sub end { print "\n[liveapi closed]" }
sub uapi {
 die unless "@_[1,2] $_[3]{name}" eq 'Features has_feature thebackup';
 return { cpanelresult => { result => { status => 1, data => -e '/tmp/no-feature' ? 0 : 1 } } };
}
1;
PM
for user in partner root; do
 su -s /bin/sh "$user" -c "REMOTE_USER=$user REQUEST_METHOD=GET SERVER_PROTOCOL=HTTP/1.1 HTTP_HOST=lab.example perl /packaging/panel.pl" >/tmp/page
 perl -0777 -ne 'exit !(/\AContent-Type: text\/html[^\n]*\r\nCache-Control: no-store\r\n\r\n\[whm header TheBackup \/cgi\/addon_thebackup\.cgi jupiter\].*<iframe id="thebackup" title="TheBackup"><\/iframe>.*frame\.src = "\?view=panel" \+ .*\[whm footer jupiter\]\s*\z/s)' /tmp/page
done
view 'view=panel&lang=xx' >/tmp/page
grep -q '<iframe id="thebackup"' /tmp/page
grep -Fq 'frame.src = "?view=panel" + (language === "el" ? "&lang=el" : "");' /tmp/page
# cPanel closes the session unless its LiveAPI connection outlives the page.
cp /packaging/panel.pl /tmp/index.live.pl
for view in '' view=panel;do
 su -s /bin/sh alice -c "REMOTE_USER=alice REQUEST_METHOD=GET QUERY_STRING=$view SERVER_PROTOCOL=HTTP/1.1 HTTP_HOST=lab.example perl /tmp/index.live.pl" >/tmp/page
 if test -n "$view";then break;fi
 perl -0777 -ne 'exit !(/\AContent-Type: text\/html[^\n]*\r\nCache-Control: no-store\r\n\r\n\[cpanel header TheBackup\]\n.*<iframe id="thebackup" title="TheBackup"><\/iframe>.*frame\.src = "\?view=panel" \+ .*\[cpanel footer\]\n\n\[liveapi closed\]\z/s)' /tmp/page
done
grep -q '<title>TheBackup' /tmp/page
test "$(tail -n 1 /tmp/page)" = '[liveapi closed]'
if grep -q 'whm header' /tmp/page;then exit 1;fi
if REMOTE_USER=root REQUEST_METHOD=GET perl /tmp/index.live.pl >/dev/null 2>&1;then exit 1;fi
# A team user with a limited role can type the address.
touch /tmp/no-feature
for view in '' view=panel;do
 su -s /bin/sh alice -c "REMOTE_USER=alice REQUEST_METHOD=GET QUERY_STRING=$view SERVER_PROTOCOL=HTTP/1.1 HTTP_HOST=lab.example perl /tmp/index.live.pl" >/tmp/page
 grep -q '^Status: 403 Forbidden' /tmp/page
 if grep -q '<' /tmp/page;then exit 1;fi
done
printf %s "$payload" | su -s /bin/sh alice -c "REMOTE_USER=alice REQUEST_METHOD=POST SERVER_PROTOCOL=HTTP/1.1 HTTP_HOST=lab.example HTTPS=on HTTP_ORIGIN=https://lab.example HTTP_X_THEBACKUP=1 CONTENT_LENGTH=${#payload} CONTENT_TYPE=application/json perl /tmp/index.live.pl" >/tmp/response
grep -q '^Status: 403 Forbidden' /tmp/response
if grep -q '"Role"' /tmp/response;then exit 1;fi
rm /tmp/no-feature
# cpsrvd removes Origin and the port. Accept only a same-origin referrer.
referred(){
 printf %s "$payload" | su -s /bin/sh alice -c "REMOTE_USER=alice REQUEST_METHOD=POST SERVER_PROTOCOL=HTTP/1.1 HTTP_HOST=lab.example SERVER_PORT=2087 HTTPS=on $1 HTTP_X_THEBACKUP=1 CONTENT_LENGTH=${#payload} CONTENT_TYPE=application/json perl /packaging/panel.pl" >/tmp/response
}
referred HTTP_REFERER=https://lab.example:2087/cpsess1/cgi/addon_thebackup.cgi?view=panel
grep -q '"Role":"Account"' /tmp/response
for header in HTTP_REFERER=https://other.example/ HTTP_REFERER=https://lab.example:2087.other.example/ HTTP_REFERER=http://lab.example:2087/ HTTP_REFERER= 'HTTP_ORIGIN=https://other.example HTTP_REFERER=https://lab.example:2087/';do
 referred "$header"
 grep -q '^Status: 403' /tmp/response
done
echo 'PASS: WHM and cPanel layouts, LiveAPI lifetime and same-origin requests'
sed -i s/partner/stranger/ /var/cpanel/users/alice
expect_denied partner '{"Action":"status","Account":"alice"}'
sed -i s/123/124/ /var/cpanel/users/alice
expect_denied alice '{"Action":"status","Account":"alice"}'
report=$(thebackup points reports | perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{ID}')
test "${#report}" = 64
dircopy=$(thebackup recover reports "$report")
cmp /srv/reports/totals "$dircopy/totals"
if thebackup restore-missing reports "$report" --confirm-new-account 2>/dev/null; then exit 1;fi
mv /tmp/dirrepo /tmp/primary-offline
copyid=$(thebackup points reports mirror | perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{ID}')
test "${#copyid}" = 64
mirrored=$(thebackup recover reports "$copyid" mirror)
cmp /srv/reports/totals "$mirrored/totals"
echo 'PASS: recovery from independently encrypted secondary with primary absent'
echo 'PASS: trusted server directory, root-only scope, batch capture and verification'
umask 077
head -c 36 /dev/urandom | base64 >/root/vault.key
thebackup vault init /tmp/recovery-vault /root/vault.key
thebackup vault backup /tmp/recovery-vault /root/vault.key
vaultpoint=$(thebackup vault points /tmp/recovery-vault /root/vault.key | perl -MJSON::PP -0777 -ne 'print decode_json($_)->[0]{ID}')
copy=$(thebackup vault recover /tmp/recovery-vault /root/vault.key "$vaultpoint")
cmp /etc/thebackup/alice.json "$copy/alice.json"
for key in /etc/thebackup/*.key; do cmp "$key" "$copy/$(basename "$key")"; done
echo 'PASS: standalone encrypted configuration recovery'
echo 'PASS: Linux socket, roles, owner changes, account reuse, CGI, access limits, browse, copy, download, offline recovery'
