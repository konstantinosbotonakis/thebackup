#!/bin/bash
# Real TLS on loopback with an ephemeral CA, encrypted snapshots and two
# different virtual hosts. No listener or trust changes on the host.
set -Eeuo pipefail
trap 'echo "failed at line $LINENO: $BASH_COMMAND"' ERR
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/thebackup /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cp /tests/whm-ssl.pl /usr/local/cpanel/bin/whmapi1
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
user=${@: -2:1}
test "$user" = alice
dest="${!#}/cpmove-$user"
mkdir -p "$dest/homedir"
if test -f /tmp/home-only;then
 [[ " $* " != *' --skiphomedir '* ]]
 mkdir -p "$dest"/homedir/ssl/{keys,certs}
 cp /lab/saved.key "$dest/homedir/ssl/keys/key-1.key"
 cat /lab/saved.crt /lab/intermediate.crt >"$dest/homedir/ssl/certs/site.crt"
 exit
fi
mkdir -p "$dest"/{apache_tls/example.test,sslcerts,sslkeys}
cat /lab/saved.key /lab/saved.crt /lab/intermediate.crt >"$dest/apache_tls/example.test/combined"
cp /lab/alternate.crt "$dest/sslcerts/example.test.crt"
cp /lab/alternate.key "$dest/sslkeys/example.test.key"
cp /lab/intermediate.crt "$dest/sslcerts/example.test.cabundle"
cp /lab/unpaired.crt /lab/partial.crt /lab/foreign.crt /lab/bob.crt "$dest/sslcerts/"
cp /lab/partial.key /lab/foreign.key /lab/bob.key "$dest/sslkeys/"
ln -s /lab/unpaired.key "$dest/sslkeys/unpaired.key"
SCRIPT
chmod +x /usr/local/cpanel/{scripts/pkgacct,bin/whmapi1}
cd /lab
umask 077
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 10 -keyout ca.key -out ca.crt -subj '/CN=Lab Root' -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign,cRLSign' 2>/dev/null
issue(){
 local name=$1 issuer=$2
 openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout "$name.key" -out "$name.csr" -subj "/CN=$name" 2>/dev/null
 openssl x509 -req -in "$name.csr" -CA "$issuer.crt" -CAkey "$issuer.key" -CAcreateserial -days 5 -extfile attrs -out "$name.crt" 2>/dev/null
}
printf 'basicConstraints=critical,CA:TRUE,pathlen:0\nkeyUsage=critical,keyCertSign,cRLSign\n' >attrs
issue intermediate ca
for name in old saved alternate unpaired partial foreign bob;do
 san='DNS:example.test,DNS:www.example.test'
 case "$name" in
  partial) san=DNS:example.test;;
  foreign) san+=,DNS:bob.test;;
  bob) san=DNS:bob.test;;
  alternate) san+=,DNS:cpanel.example.test;;
 esac
 printf 'subjectAltName=%s\nbasicConstraints=CA:FALSE\nextendedKeyUsage=serverAuth\n' "$san" >attrs
 issue "$name" intermediate
done
cp ca.crt /usr/local/share/ca-certificates/thebackup-test.crt
update-ca-certificates >/dev/null
cp old.crt live.crt
cp old.key live.key
cat live.crt intermediate.crt >live.chain
cat bob.crt intermediate.crt >bob.chain
cat >nginx.conf <<'CONF'
worker_processes 1;
pid /lab/nginx.pid;
error_log /lab/nginx.log;
events { worker_connections 128; }
http {
 access_log off;
 server {
  listen 127.0.0.1:443 ssl;
  server_name example.test www.example.test;
  ssl_certificate /lab/live.chain;
  ssl_certificate_key /lab/live.key;
  return 200 "alice";
 }
 server {
  listen 127.0.0.1:443 ssl;
  server_name bob.test;
  ssl_certificate /lab/bob.chain;
  ssl_certificate_key /lab/bob.key;
  return 200 "bob";
 }
}
CONF
# In an emulated container the web server misses some reload signals, so every
# change of its files stops and starts it.
cat >/lab/restart-web <<'SCRIPT'
#!/bin/bash
set -eu
nginx -t -q -c /lab/nginx.conf
if test -s /lab/nginx.pid;then nginx -s stop -c /lab/nginx.conf;fi
for _ in $(seq 100);do if test ! -s /lab/nginx.pid;then break;fi;sleep .05;done
nginx -c /lab/nginx.conf >/dev/null 2>&1
SCRIPT
chmod 700 /lab/restart-web
/lab/restart-web
fingerprint(){ openssl x509 -in "$1.crt" -outform DER | sha256sum | cut -d' ' -f1; }
# The web server needs a moment after a restart.
served(){
 local digest trusted=(-verify_hostname "$1" -verify_return_error -CAfile ca.crt)
 if [[ $2 = homemade ]];then trusted=();fi
 for _ in $(seq 50);do
  digest=$(openssl s_client -connect 127.0.0.1:443 -servername "$1" "${trusted[@]}" </dev/null 2>/dev/null | openssl x509 -outform DER 2>/dev/null | sha256sum | cut -d' ' -f1) || :
  if [[ $digest = "$(fingerprint "$2")" ]];then return;fi
  sleep .1
 done
 echo "$1 does not serve the certificate $2"
 return 1
}
served example.test old
served bob.test bob
thebackup enrol alice /tmp/repo-alice --reseller
start(){
 thebackup serve 2>>/tmp/service-log &
 pid=$!
 for i in $(seq 100);do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
start
trap 'kill "$pid";wait "$pid";nginx -s quit -c /lab/nginx.conf' EXIT
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
denied(){ if ctl "$1" "$2" >/dev/null 2>&1;then echo 'Unexpected access';exit 1;fi; }
waitjob(){
 for n in $(seq 260);do
  status=$(ctl root '{"Action":"status","Account":"alice"}')
  current=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]]; then echo "got $current instead of $1";tail -6 /tmp/service-log;exit 1;fi
  sleep .25
 done
 exit 1
}
limits(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
jobid(){ printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}'; }
snapshot(){
 ctl root "$(printf '{"Account":"alice","Action":"backup","PlanID":"%s"}' "$1")" >/dev/null
 waitjob Completed
 point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
 sites=$(printf '{"Action":"sslSites","Account":"alice","ID":"%s"}' "$point")
 review=$(printf '{"Action":"sslReview","Account":"alice","ID":"%s","Target":"example.test"}' "$point")
}
selectcert(){
 ctl "$1" "$review" | POINT="$point" SELECT="$(fingerprint "$2")" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{SSL};
 print encode_json({Account=>"alice",Action=>"restoreSSL",ID=>$ENV{POINT},Target=>"example.test",SSL=>{Revision=>$d->{Revision},Fingerprint=>$ENV{SELECT},Confirm=>JSON::PP::true}});'
}
undojob(){ printf '{"Account":"alice","Action":"undoSSL","ID":"%s"}' "$(jobid)"; }
snapshot ""
denied alice "$sites"
denied partner "$review"
ctl root '{"Action":"policy","Account":"alice","SSLRecovery":true}' >/dev/null
denied partner "$sites"
denied bob "$review"
touch /tmp/disabled
denied alice "$review"
rm /tmp/disabled
ctl alice "$sites" | perl -MJSON::PP -0777 -ne 'die unless join(",",@{decode_json($_)->{SSLSites}}) eq "example.test"'
denied alice "$(printf '{"Action":"sslReview","Account":"alice","ID":"%s","Target":"bob.test"}' "$point")"
ctl alice "$review" | OLD="$(fingerprint old)" perl -MJSON::PP -0777 -ne '
 die if /PRIVATE KEY|BEGIN CERTIFICATE|bob\.test/;
 my $s=decode_json($_)->{SSL};
 die unless $s->{UndoPossible} && $s->{Current}{Fingerprint} eq $ENV{OLD};
 my @available=grep {!$_->{Issue}} @{$s->{Options}};
 die unless @available==2 && @{$s->{Options}}==4;'
echo 'PASS: trusted certificate paths, key pairing, alias coverage, domain isolation and protected response'
denied alice "$(selectcert alice partial)"
denied alice "$(selectcert alice unpaired)"
denied alice "$(selectcert alice foreign)"
chosen=$(selectcert alice saved)
denied root "$chosen"
denied alice "$(printf %s "$chosen" | sed 's/true/false/')"
limits true
ctl alice "$chosen" >/dev/null
touch /tmp/alias
limits false
waitjob Conflict
rm /tmp/alias
limits true
ctl alice "$chosen" >/dev/null
touch /tmp/reassigned
limits false
waitjob Failed
rm /tmp/reassigned
test ! -e /tmp/installs
served example.test old
echo 'PASS: changed virtual host and revoked ownership blocked before installation'
touch /tmp/no-ack
ctl alice "$chosen" >/dev/null
waitjob Completed
rm /tmp/no-ack
test "$(wc -l </tmp/installs)" = 1
served example.test saved
served www.example.test saved
served bob.test bob
denied alice "$chosen"
undo=$(undojob)
kill "$pid";wait "$pid";start
denied root "$undo"
denied partner "$undo"
ctl alice "$undo" >/dev/null
waitjob Completed
served example.test old
denied alice "$undo"
echo 'PASS: HTTPS/SNI checks, lost acknowledgement reconciliation and guarded undo after restart'
# AutoSSL also covers the service names. The certificate before it did not, and
# must come back all the same.
ctl alice "$(selectcert alice alternate)" >/dev/null
waitjob Completed
served example.test alternate
ctl alice "$(undojob)" >/dev/null
waitjob Completed
served example.test old
echo 'PASS: undo after a certificate with more names'
touch /tmp/home-only
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"Website TLS","Scope":{"Parts":["ssl"]}}}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[0]{ID}')
test "${#plan}" = 64
snapshot "$plan"
denied partner "$review"
other=$(ctl partner '{"Action":"status","Account":"alice"}')
[[ $other != *"$point"* ]]
ctl alice "$review" | perl -MJSON::PP -0777 -ne 'my $d=decode_json($_)->{SSL};die unless @{$d->{Options}}==1 && !$d->{Options}[0]{Issue}'
denied alice "$(printf '{"Action":"download","Account":"alice","ID":"%s","Path":"ssl/keys/key-1.key"}' "$point")"
echo 'PASS: SSL-only snapshot with home store, no reseller access or private-key download'
touch /tmp/reject
ctl root "$(selectcert root saved)" >/dev/null
waitjob Failed
rm /tmp/reject
served example.test old
# A homemade certificate with the rights of an authority, as openssl makes it.
# The one of cPanel also names the services, which the saved one does not cover.
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 5 -keyout homemade.key -out homemade.crt -subj /CN=example.test -addext 'subjectAltName=DNS:example.test,DNS:www.example.test,DNS:cpanel.example.test' 2>/dev/null
openssl x509 -in homemade.crt -noout -text | grep -q CA:TRUE
cp homemade.crt live.crt;cp homemade.crt live.chain;cp homemade.key live.key
/lab/restart-web
served example.test homemade
ctl root "$review" | OWN="$(fingerprint homemade)" perl -MJSON::PP -0777 -ne 'my $s=decode_json($_)->{SSL};die unless $s->{Current}{Fingerprint} eq $ENV{OWN} && !$s->{UndoPossible}'
ctl root "$(selectcert root saved)" >/dev/null
waitjob Completed
served example.test saved
cp old.crt live.crt;cp old.key live.key;cat old.crt intermediate.crt >live.chain
/lab/restart-web
served example.test old
echo 'PASS: homemade certificate replaced by the saved one, without promising an undo'
# Behind NAT, cPanel can name the public address, which this server does not
# have. Its list says which local address stands behind it.
relive(){
 cp "$1.crt" live.crt;cp "$1.key" live.key;cat "$1.crt" intermediate.crt >live.chain
 /lab/restart-web
 served example.test "$1"
}
touch /tmp/nat
ctl root "$(selectcert root saved)" >/dev/null
waitjob Partial
served example.test saved
echo 'PASS: public address without a known local one stays unconfirmed'
relive old
printf '192.0.2.4 203.0.113.70\n192.0.2.5 203.0.113.7\n127.0.0.1 203.0.113.7\n' >/var/cpanel/cpnat
ctl root "$review" | perl -MJSON::PP -0777 -ne 'die unless decode_json($_)->{SSL}{UndoPossible}'
ctl root "$(selectcert root saved)" >/dev/null
waitjob Completed
served example.test saved
ctl root "$(undojob)" >/dev/null
waitjob Completed
served example.test old
touch /tmp/no-reload
ctl root "$(selectcert root saved)" >/dev/null
waitjob Partial
served example.test old
rm /tmp/no-reload /tmp/nat /var/cpanel/cpnat
relive old
echo 'PASS: website behind NAT verified at its local address, and an old certificate noticed there'
rm /tmp/installs
touch /tmp/no-reload
ctl root "$(selectcert root saved)" >/dev/null
waitjob Partial
[[ $status = *'"Unconfirmed":true'* ]]
test "$(wc -l </tmp/installs)" = 1
served example.test old
served bob.test bob
echo 'PASS: stale HTTPS listener reported an unverified installation'
rm /tmp/no-reload
cp old.crt live.crt
cp old.key live.key
cat old.crt intermediate.crt >live.chain
cp live.chain old.chain
# A separate stale SNI route for www must prevent a success result even
# when the main website is serving the expected certificate.
sed -i 's/server_name example.test www.example.test;/server_name example.test;/' nginx.conf
sed -i '/^http {/a\ server { listen 127.0.0.1:443 ssl; server_name www.example.test; ssl_certificate /lab/old.chain; ssl_certificate_key /lab/old.key; return 200 "www"; }' nginx.conf
ctl root "$(selectcert root saved)" >/dev/null
waitjob Partial
test "$(wc -l </tmp/installs)" = 2
served example.test saved
served www.example.test old
served bob.test bob
if grep -REq 'PRIVATE KEY' /var/lib/thebackup /tmp/service-log;then echo 'Key leaked';exit 1;fi
echo 'PASS: stale www alias detected independently, sibling HTTPS unchanged, no key in state or logs'
