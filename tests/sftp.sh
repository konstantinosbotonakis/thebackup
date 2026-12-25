#!/bin/sh
# Run only within the disposable, network-isolated test image.
set -eu
test -f /.dockerenv
test ! -e /root/.ssh
mkdir -m 700 /root/.ssh
ssh-keygen -q -t ed25519 -N '' -f /root/.ssh/id_ed25519
cp /root/.ssh/id_ed25519.pub /root/.ssh/authorized_keys
ssh-keygen -q -t ed25519 -N '' -f /tmp/hostkey
printf '127.0.0.1 ' > /root/.ssh/known_hosts
cat /tmp/hostkey.pub >> /root/.ssh/known_hosts
cat >/root/.ssh/config <<'CONFIG'
Host lab
 HostName 127.0.0.1
 BatchMode yes
 StrictHostKeyChecking yes
CONFIG
/usr/sbin/sshd -h /tmp/hostkey -o ListenAddress=127.0.0.1 -o PasswordAuthentication=no -o PermitRootLogin=prohibit-password
if [ "${1:-}" = prepare ];then exit 0;fi
export TEST_RESTIC=/restic TEST_SFTP=sftp:lab:/tmp/thebackup-
bash /tests/go.sh service TestResticRoundTrip
bash /tests/switch-remote.sh sftp
# Last, because it stops the SSH server.
exec bash /tests/go.sh storage TestFrozenSFTP
