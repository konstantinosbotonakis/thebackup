# Sourced by conditions.sh in its synthetic Linux container.
test -e /.dockerenv
notice_tests(){
 local listing='{"Action":"list"}' read='{"Action":"privacy"}'
 local proposed='{"Action":"savePrivacy","Notices":{"Agreement":"Only recover your data.","Policy":"<b>Local processing.</b>"}}'
 local download fetch before after current challenge acct owner receipt request
 download=$(printf '{"Action":"download","Account":"alice","ID":"%s","Path":"homedir/site/index.php"}' "$point")
 ctl alice "$download" >/dev/null
 waitjob Completed
 fetch=$(printf %s "$status" |perl -MJSON::PP -0777 -ne 'print encode_json({Action=>"fetch",Account=>"alice",ID=>decode_json($_)->{State}{Jobs}[0]{ID}})')
 ctl alice "$fetch"|grep -qx 'synthetic alice'
 deny ctl alice "$proposed"
 deny ctl partner "$proposed"
 ctl root "$proposed" >/dev/null
 deny ctl root "$proposed"
 test "$(stat -c '%U:%a' /etc/thebackup/privacy-notices)" = root:600
 deny ctl bob "$read"
 local form
 form=$(printf '%s' "$fetch"|perl -MJSON::PP -0777 -ne 'print "account=alice&id=",decode_json($_)->{ID}')
 printf '%s' "$form"|su -s /bin/sh alice -c "REMOTE_USER=alice REQUEST_METHOD=POST SERVER_PROTOCOL=HTTP/1.1 HTTP_HOST=lab.example HTTPS=on HTTP_ORIGIN=https://lab.example CONTENT_LENGTH=${#form} CONTENT_TYPE=application/x-www-form-urlencoded /usr/local/thebackup/thebackup panel" >/lab/download
 grep -qi '^Status: 428' /lab/download
 grep -qi '^Content-Type: text/plain' /lab/download
 grep -qx 'Refresh to continue.' /lab/download
 if grep -q 'synthetic alice' /lab/download;then exit 1;fi
 for request in "$listing" "$copy" "$download" "$fetch" '{"Action":"status","Account":"alice"}';do
  if challenge=$(ctl alice "$request" 2>/lab/err);then exit 1;fi
  grep -q '^428 ' /lab/err
  printf '%s' "$challenge"|perl -MJSON::PP -0777 -ne '
   my $d=decode_json($_);
   die if $d->{Accounts} || $d->{State} || /synthetic alice/;
   die unless $d->{Privacy}{Policy} eq "<b>Local processing.</b>" && !$d->{Privacy}{AcceptedAt};'
 done
 acct=$(ctl alice "$read"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Privacy}{Approval}')
 owner=$(ctl partner "$read"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Privacy}{Approval}')
 test "$acct" != "$owner"
 request=$(printf '{"Action":"acceptPrivacy","Approval":"%s","Agree":true,"AcknowledgePolicy":true}' "$acct")
 deny ctl partner "$request"
 deny ctl root "$request"
 deny ctl alice "$(printf '%s' "$request"|sed 's/"Agree":true/"Agree":false/')"
 deny ctl alice "$(printf '%s' "$request"|sed 's/"AcknowledgePolicy":true/"AcknowledgePolicy":false/')"
 ctl alice "$request"|grep -q AcceptedAt
 before=$(ctl alice "$read")
 ctl alice "$request" >/dev/null
 after=$(ctl alice "$read")
 test "$before" = "$after"
 deny ctl partner "$listing"
 ctl alice "$fetch" |grep -qx 'synthetic alice'
 receipt=/var/lib/thebackup/privacy-$(id -u alice)
 test "$(stat -c '%U:%a' "$receipt")" = root:600
 if grep -qE 'alice|data|Local processing' "$receipt";then exit 1;fi
 stop
 start
 ctl alice "$fetch" |grep -qx 'synthetic alice'
 current=$(ctl root "$read"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Privacy}{Revision}')
 ctl root "$(printf '{"Action":"savePrivacy","Notices":{"Revision":"%s","Agreement":"Only recover your data.","Policy":"<b>Local processing.</b>"}}' "$current")" >/dev/null
 ctl alice "$listing"|grep -q '"PrivacyEnabled":true'
 ctl root "$(printf '{"Action":"savePrivacy","Notices":{"Revision":"%s","Policy":"New policy."}}' "$current")" >/dev/null
 deny ctl alice "$fetch"
 deny ctl alice "$request"
 acct=$(ctl alice "$read"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Privacy}{Approval}')
 ctl alice "$(printf '{"Action":"acceptPrivacy","Approval":"%s","AcknowledgePolicy":true}' "$acct")" >/dev/null
 ctl alice "$fetch"|grep -qx 'synthetic alice'
 chmod 644 "$receipt"
 deny ctl alice "$listing"
 chmod 600 "$receipt"
 current=$(ctl root "$read"|perl -MJSON::PP -0777 -ne 'print decode_json($_)->{Privacy}{Revision}')
 ctl root "$(printf '{"Action":"savePrivacy","Notices":{"Revision":"%s"}}' "$current")" >/dev/null
 ctl partner "$listing"|grep -q '"Role":"Reseller"'
 echo 'PASS: provider notices gate live list, status, restores and ready downloads with private versioned per-actor receipts'
}
notice_tests
