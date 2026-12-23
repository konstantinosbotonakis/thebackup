package main

import (
	"testing"
	"time"
)

func TestDirectoryScope(t *testing.T) {
	for _, dir := range []string{"", "..", "/", "/proc", "/sys/kernel", "/dev/null", "/run", "/var/lib", "/etc", "/etc/thebackup", "/var/lib/thebackup/data", "/srv/../etc", "/srv/data/repo", "/srv/data"} {
		if validDirectory(dir, "/srv/data/repo") == nil {
			t.Errorf("allowed %s", dir)
		}
	}
	must(t, validDirectory("/srv/reports", "sftp:lab:/backups/reports"))
	r := Repository{Account: Account{Identity: Identity{Name: "reports"}, Directory: "/srv/reports"}, Work: t.TempDir()}
	if r.role(1001) != "" || r.role(0) != "Administrator" {
		t.Fatal("directory visibility")
	}
	tenant, err := openTenant(r)
	must(t, err)
	if tenant.request(Request{Action: "copy", Path: "homedir"}, 0, "Administrator", time.Now()) != denied {
		t.Fatal("directory delivered to account")
	}
}
