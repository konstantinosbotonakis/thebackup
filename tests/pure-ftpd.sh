#!/bin/bash
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/{thebackup,pure-ftpd} /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
adduser -D alice
printf 'STARTDATE=123\nOWNER=root\n' >/var/cpanel/users/alice
cp /tests/whm-ftp.pl /usr/local/cpanel/bin/whmapi1
cp /usr/local/cpanel/bin/whmapi1 /usr/local/cpanel/bin/uapi
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/sh
set -eu
test "$2" = alice
mkdir -p "$3/cpmove-alice/homedir"
cp /lab/ftp-users "$3/cpmove-alice/proftpdpasswd"
SCRIPT
chmod +x /usr/local/cpanel/{bin/{whmapi1,uapi},scripts/pkgacct}
cd /lab
umask 077
dir=/home/alice/public_html/incoming
mkdir -p "$dir"
chown -R alice:alice /home/alice/public_html
touch simulate-quotas
pw=$(openssl rand -hex 25)
hash=$(printf '%s\n' "$pw" | openssl passwd -6 -stdin)
printf 'sync.team@example.test:%s:%s:%s:1:%s:/bin/false\n' "$hash" "$(id -u alice)" "$(id -g alice)" "$dir" >ftp-users
unset hash
thebackup enrol alice /tmp/repo-alice
thebackup serve &
pid=$!
trap 'kill "$pid";wait "$pid";if [[ -n ${ftpPid:-} ]];then kill "$ftpPid";wait "$ftpPid" || test $? = 143;fi' EXIT
for n in $(seq 100);do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then break;fi;sleep .1;done
waitjob(){
 for n in $(seq 180);do
  status=$(thebackup ctl <<<'{"Action":"status","Account":"alice"}')
  current=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == Completed ]];then return;fi
  [[ $current == Queued || $current == Running ]]
  sleep .2
 done
 exit 1
}
thebackup ctl <<<'{"Action":"backup","Account":"alice"}' >/dev/null
waitjob
point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
# Drop the synthetic fixture before restoring it from the encrypted snapshot.
: >ftp-users
printf '{"Account":"alice","Action":"ftpReview","ID":"%s"}' "$point" | thebackup ctl | POINT="$point" perl -MJSON::PP -0777 -ne '
 my $a=decode_json($_)->{FTP}{Accounts}[0];
 die unless $a->{CanKeepPassword} && $a->{Saved}{QuotaMB}==1;
 print encode_json({Action=>"restoreFTP",Account=>"alice",ID=>$ENV{POINT},Target=>$a->{Saved}{Login},FTP=>{Revision=>$a->{Revision},Confirm=>JSON::PP::true,KeepPassword=>JSON::PP::true}});' | thebackup ctl >/dev/null
waitjob
# Apply only values returned by the restored virtual-user record.
test "$(wc -l <ftp-users)" = 1
awk -F: '{printf "%s:%s:%s:%s::%s/./::::::::::::\n",$1,$2,$3,$4,$6}' ftp-users >pure-users
pure-pw usermod "$(cut -d: -f1 ftp-users)" -f /lab/pure-users -N "$(cut -d: -f5 ftp-users)"
pure-pw mkdb /lab/users.pdb -f /lab/pure-users
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -keyout ftp.key -out ftp.crt -subj '/CN=localhost' -addext 'subjectAltName=DNS:localhost,IP:127.0.0.1' 2>/dev/null
cat ftp.crt ftp.key >/etc/ssl/private/pure-ftpd.pem
pure-ftpd -4 -A -E -H -u 100 -l puredb:/lab/users.pdb -S 127.0.0.1,2121 -Y 2 -p 31000:31010 >ftp.log 2>&1 &
ftpPid=$!
for n in $(seq 100);do
 kill -0 "$ftpPid"
 if (printf 'QUIT\r\n' >/dev/tcp/127.0.0.1/2121) 2>/dev/null;then break;fi
 sleep .1
done
upload(){
 printf 'user = "sync.team@example.test:%s"\n' "$pw" | curl --config - --noproxy '*' --max-time 10 --ssl-reqd --cacert ftp.crt -s -T "$1" -w '%{response_code}' "ftp://127.0.0.1:2121/$1"
}
dd if=/dev/zero of=small bs=1024 count=4 2>/dev/null
dd if=/dev/zero of=large bs=1024 count=1100 2>/dev/null
test "$(upload small)" = 226
cmp small "$dir/small"
if code=$(upload large);then echo 'Quota not enforced';exit 1;fi
test "$code" = 552
cmp small "$dir/small"
test ! -e "$dir/large"
echo 'PASS: restored login, folder and 1 MiB Pure-FTPd quota accepted a 4 KiB FTPS upload and rejected 1,100 KiB (552)'
