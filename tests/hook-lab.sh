#!/bin/bash
# Called only by the synthetic Alpine fixtures.
test -e /.dockerenv && test -e /usr/local/thebackup/thebackup || exit 1
runner=thebackup-hooks
scripts=/usr/local/libexec/thebackup-hooks
addgroup -S "$runner"
adduser -S -D -H -s /sbin/nologin -G "$runner" "$runner"
mkdir -p "$scripts"
mkdir -m 700 /var/tmp/receipts
chown "$runner:$runner" /var/tmp/receipts
cat > "$scripts/record" <<'SCRIPT'
#!/bin/sh
set -eu
test "$(id -un)" = thebackup-hooks
test "$(id -Gn)" = thebackup-hooks
test ! -r /etc/thebackup
test ! -r /var/lib/thebackup
test -z "${LAB_PRIVATE:-}"
test "$#" = 0
test "$PWD" = /
cat >>/var/tmp/receipts/events
echo 'private output omitted' >&2
SCRIPT
printf '#!/bin/sh\nexit 2\n' >"$scripts/reject"
printf '#!/bin/sh\nsleep 30\n' >"$scripts/slow"
chmod 0755 "$scripts"/*
view(){ ctl root '{"Action":"hooks"}'; }
makeHook(){
 view | NAME="$1" SCRIPT="$2" EVENT="$3" PHASE="$4" ACCOUNT="${5:-alice}" PLAN="${6:-}" TIME="${7:-5}" perl -MJSON::PP -0777 -ne '
 my $v=decode_json($_)->{Hooks};
 my ($t)=grep {$_->{Account} eq $ENV{ACCOUNT}} @{$v->{Targets}};
 my $file=$ENV{SCRIPT};
 die unless $v->{Programs}{$file} && $v->{Runner};
 my $hook={Name=>$ENV{NAME},Script=>$file,Event=>$ENV{EVENT},When=>$ENV{PHASE},Timeout=>int($ENV{TIME}),SHA256=>$v->{Programs}{$file},Runner=>$v->{Runner},Fields=>[$ENV{EVENT}=~/Job$/?qw(timing definition plan size):qw(timing point plan size)],PlanID=>$ENV{PLAN}};
 if ($t) { $hook->{Account}=$t->{Account};$hook->{Binding}=$t->{Binding}; }
 print encode_json({Action=>"saveHook",Approval=>$v->{Revision},Hook=>$hook});'
}
add(){ ctl root "$(makeHook "$@")" >/dev/null; }
change(){
 local req
 req=$(view| NAME="$2" ACTION="$1" perl -MJSON::PP -0777 -ne '
 my $v=decode_json($_)->{Hooks};
 my ($h)=grep {$_->{Name} eq $ENV{NAME}} @{$v->{Items}};
 die unless $h;
 print encode_json({Action=>$ENV{ACTION},Approval=>$v->{Revision},Hook=>{ID=>$h->{ID}}});')
 ctl root "$req" >/dev/null
}
