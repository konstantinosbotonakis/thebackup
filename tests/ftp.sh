#!/bin/bash
# Real TLS and virtual accounts on loopback. Keep the ephemeral test
# passwords out of process arguments, logs, source and the panel.
set -euo pipefail
test -e /.dockerenv
test ! -e /usr/local/cpanel
mkdir -p /usr/local/thebackup /usr/local/cpanel/{bin,scripts} /run/{thebackup,proftpd} /var/cpanel/users
mkdir -m 700 /etc/thebackup /var/lib/thebackup /lab
cp /thebackup /usr/local/thebackup/thebackup
cp /restic /usr/local/thebackup/restic
export PATH=/usr/local/thebackup:$PATH
for u in alice bob partner;do
 adduser -D "$u"
 printf 'STARTDATE=123\nOWNER=partner\n' >"/var/cpanel/users/$u"
done
cp /tests/whm-ftp.pl /usr/local/cpanel/bin/whmapi1
cp /usr/local/cpanel/bin/whmapi1 /usr/local/cpanel/bin/uapi
cat >/usr/local/cpanel/scripts/pkgacct <<'SCRIPT'
#!/bin/bash
set -eu
user=${@: -2:1}
test "$user" = alice
dest="${!#}/cpmove-$user"
mkdir -p "$dest/homedir"
if [[ " $* " != *' --skipftpusers '* ]];then
 grep '@example.test:' /lab/ftp-users >"$dest/proftpdpasswd"
fi
SCRIPT
chmod +x /usr/local/cpanel/{bin/{whmapi1,uapi},scripts/pkgacct}
cd /lab
umask 077
for name in old incoming shared media new; do
 mkdir -p "/home/alice/public_html/$name"
 echo "$name" >"/home/alice/public_html/$name/check.txt"
done
mkdir -p /home/bob/isolated
echo sibling >/home/bob/isolated/check.txt
chown -R alice:alice /home/alice/public_html
chown -R bob:bob /home/bob/isolated
pw=$(openssl rand -hex 25)
other=$(openssl rand -hex 25)
account(){
 local hash
 hash=$(printf '%s\n' "$4" | openssl passwd -6 -stdin)
 printf '%s:%s:%s:%s:%s:/home/%s/%s:/bin/false\n' "$1" "$hash" "$(id -u "$2")" "$(id -g "$2")" "$5" "$2" "$3"
}
account sync.team@example.test alice public_html/incoming "$pw" 50 >ftp-users
account publish@example.test alice public_html/shared "$pw" 120 >>ftp-users
account sender@example.test alice public_html/media "$pw" 0 >>ftp-users
account upload@example.test alice public_html/new "$pw" 25 >>ftp-users
account sibling@bob.test bob isolated "$other" 0 >>ftp-users
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -keyout ftp.key -out ftp.crt -subj '/CN=localhost' -addext 'subjectAltName=DNS:localhost,IP:127.0.0.1' 2>/dev/null
cat >ftpd.conf <<'CONF'
ModulePath /usr/lib/proftpd
LoadModule mod_tls.c
ServerName "FTP lab"
ServerType standalone
DefaultAddress 127.0.0.1
SocketBindTight on
UseIPv6 off
UseReverseDNS off
Port 2121
User proftpd
Group ftp
RequireValidShell off
AuthOrder mod_auth_file.c
AuthUserFile /lab/ftp-users
DefaultRoot ~
PassivePorts 31000 31010
TLSEngine on
TLSProtocol TLSv1.2 TLSv1.3
TLSRequired on
TLSVerifyClient off
TLSRSACertificateFile /lab/ftp.crt
TLSRSACertificateKeyFile /lab/ftp.key
SystemLog /lab/daemon.log
TLSLog /lab/tls.log
PidFile /lab/pid
ScoreboardFile /lab/scoreboard
CONF
proftpd -n -c /lab/ftpd.conf >/lab/ftp.log 2>&1 &
ftpPid=$!
trap 'if [[ -n ${pid:-} ]];then kill "$pid";wait "$pid";fi;kill "$ftpPid";wait "$ftpPid" || test $? = 143' EXIT
for n in $(seq 100);do
 if ! kill -0 "$ftpPid" 2>/dev/null;then exit 1;fi
 if (printf "QUIT\r\n" >/dev/tcp/127.0.0.1/2121) 2>/dev/null;then break;fi
 sleep .1
done
fetch(){
 printf 'user = "%s:%s"\n' "$1" "$2" | curl --config - --noproxy '*' --max-time 10 --ssl-reqd --cacert ftp.crt -fsS 'ftp://127.0.0.1:2121/check.txt' | cmp - "$3/check.txt"
}
fetch sync.team@example.test "$pw" /home/alice/public_html/incoming
fetch sibling@bob.test "$other" /home/bob/isolated
thebackup enrol alice /tmp/repo-alice --reseller
start(){
 thebackup serve 2>>/lab/service-log &
 pid=$!
 for i in $(seq 100);do if test -S /run/thebackup/panel.sock && thebackup ctl <<<'{"Action":"list"}' >/dev/null 2>&1;then return;fi;sleep .1;done
 exit 1
}
start
ctl(){ printf '%s' "$2" | su -s /bin/sh "$1" -c '/usr/local/thebackup/thebackup ctl'; }
denied(){ if ctl "$1" "$2" >/dev/null 2>&1;then echo 'Unexpected access';exit 1;fi; }
waitjob(){
 for n in $(seq 220);do
  status=$(ctl root '{"Action":"status","Account":"alice"}')
  current=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{State}')
  if [[ $current == "$1" ]];then return;fi
  if [[ $current != Queued && $current != Running ]]; then echo "got $current instead of $1";tail -5 /lab/service-log;exit 1;fi
  sleep .2
 done
 exit 1
}
limits(){ ctl root "{\"Action\":\"queueLimits\",\"Limits\":{\"Workers\":2,\"BackupWorkers\":2,\"Paused\":$1}}" >/dev/null; }
jobid(){ printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Jobs}[0]{ID}'; }
snapshot(){
 ctl root "$(printf '{"Account":"alice","Action":"backup","PlanID":"%s"}' "$1")" >/dev/null
 waitjob Completed
 point=$(printf %s "$status" | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Points}[0]{ID}')
 review=$(printf '{"Action":"ftpReview","Account":"alice","ID":"%s"}' "$point")
}
selectftp(){
 ctl "$1" "$review" | POINT="$point" LOGIN="$2@example.test" KEEP="$3" perl -MJSON::PP -0777 -ne '
 my $d=decode_json($_)->{FTP};
 my ($item)=grep {$_->{Saved}{Login} eq $ENV{LOGIN}} @{$d->{Accounts}};
 die if !$item || $item->{Issue};
 print encode_json({Account=>"alice",Action=>"restoreFTP",ID=>$ENV{POINT},Target=>$ENV{LOGIN},FTP=>{Revision=>$item->{Revision},Confirm=>JSON::PP::true,KeepPassword=>$ENV{KEEP}?JSON::PP::true:JSON::PP::false}});'
}
undojob(){ printf '{"Account":"alice","Action":"undoFTP","ID":"%s"}' "$(jobid)"; }
snapshot ""
ordinary=$review
touch simulate-quotas
plan=$(ctl root '{"Action":"savePlan","Account":"alice","Plan":{"Name":"FTP only","Scope":{"Parts":["ftp"]}}}' | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{State}{Plans}[0]{ID}')
test "${#plan}" = 64
snapshot "$plan"
sed -i -e '/^sync.team@/d' -e '/^sender@/d' -e '/^upload@/d' -e '/^publish@/s|:120:/home/alice/public_html/shared|:20:/home/alice/public_html/old|' ftp-users
fetch publish@example.test "$pw" /home/alice/public_html/old
denied alice "$review"
denied partner "$review"
ctl root '{"Action":"policy","Account":"alice","FTPRecovery":true}' >/dev/null
denied partner "$review"
denied bob "$review"
partner=$(ctl partner '{"Action":"status","Account":"alice"}')
[[ $partner != *"$point"* ]]
touch disabled
denied alice "$review"
rm disabled
ctl alice "$review" | perl -MJSON::PP -0777 -ne '
 die if /\$6\$|bob\.test|anonymous|logaccess|pass_hash/;
 my $d=decode_json($_)->{FTP};
 die unless @{$d->{Accounts}}==4;
 my ($a)=grep {$_->{Saved}{Login} eq "sync.team\@example.test"} @{$d->{Accounts}};
 my ($b)=grep {$_->{Saved}{Login} eq "publish\@example.test"} @{$d->{Accounts}};
 die unless $a->{CanKeepPassword} && $a->{Saved}{QuotaMB}==50 && $b->{Saved}{QuotaMB}==120 && $b->{Current}{QuotaMB}==20;'
account extra@example.test alice public_html/new "$pw" 75 >>ftp-users
rm calls
one=$(ctl root "$review")
sort calls | uniq -c | awk '{print $2"="$1}' | paste -sd, | grep -qx 'get_ftp_daemon_info=1,list_domains=1,list_ftp_with_disk=1,strict=1'
touch no-batch
test "$(ctl root "$review")" = "$one"
grep -c '^get_quota$' calls | grep -qx 2
rm no-batch
sed -i '/^extra@/d' ftp-users
echo 'PASS: encrypted FTP-only backup, account type, selection, quota and isolation'
echo 'PASS: all rounded quotas confirmed in one call, or one by one where cPanel refuses that'
chosen=$(selectftp alice sync.team 1)
denied root "$chosen"
denied alice "$(printf '%s' "$chosen" | sed 's/"Confirm":true/"Confirm":false/')"
denied alice "$(printf '{"Account":"alice","Action":"download","ID":"%s","Path":"proftpdpasswd"}' "$point")"
denied partner "$(printf '{"Account":"alice","Action":"download","ID":"%s","Path":"thebackup-ftp.json"}' "$point")"
limits true
ctl alice "$chosen" >/dev/null
touch reassigned
limits false
waitjob Conflict
rm reassigned
limits true
ctl alice "$chosen" >/dev/null
mv /home/alice/public_html/incoming /home/alice/public_html/kept
ln -s /home/bob/isolated /home/alice/public_html/incoming
limits false
waitjob Conflict
unlink /home/alice/public_html/incoming
mv /home/alice/public_html/kept /home/alice/public_html/incoming
test ! -e operations
echo 'PASS: reassigned domain and substituted directory stopped before creation'
ctl alice "$chosen" >/dev/null
waitjob Completed
test "$(cat operations)" = add_ftp-preserve
fetch sync.team@example.test "$pw" /home/alice/public_html/incoming
denied alice "$chosen"
denied alice "$(undojob)"
echo 'PASS: recovered dotted login with its previous credential and verified real FTPS retrieval'
denied alice "$(selectftp alice publish 1)"
ctl alice "$(selectftp alice publish 0)" >/dev/null
waitjob Completed
fetch publish@example.test "$pw" /home/alice/public_html/shared
undo=$(undojob)
kill "$pid";wait "$pid";start
denied root "$undo"
denied partner "$undo"
ctl alice "$undo" >/dev/null
waitjob Completed
fetch publish@example.test "$pw" /home/alice/public_html/old
denied alice "$undo"
echo 'PASS: directory and quota changes, preserved password, guarded undo after restart'
ctl root "$(selectftp root sender 0)" >/dev/null
waitjob Completed
[[ $status = *'"FTPReset":true'* ]]
test "$(tail -1 operations)" = add_ftp-reset
touch lost-ack
ctl root "$(selectftp root upload 1)" >/dev/null
waitjob Partial
rm lost-ack
test "$(grep -c ^add_ftp-preserve operations)" = 2
fetch upload@example.test "$pw" /home/alice/public_html/new
touch reject-folder
ctl root "$(selectftp root publish 0)" >/dev/null
waitjob Partial
rm reject-folder
fetch publish@example.test "$pw" /home/alice/public_html/old
fetch sibling@bob.test "$other" /home/bob/isolated
rm simulate-quotas
ctl root "$ordinary" | perl -MJSON::PP -0777 -ne 'my $d=decode_json($_)->{FTP};die unless $d->{Daemon} eq "proftpd" && $d->{Accounts}[0]{Saved}{QuotaMB}==-1'
if grep -REq '\$6\$|pass_hash' /var/lib/thebackup /lab/service-log;then echo 'Credential disclosed';exit 1;fi
echo 'PASS: password reset requirement, uncertain create, partial update, non-quota daemon and sibling FTPS isolation'
