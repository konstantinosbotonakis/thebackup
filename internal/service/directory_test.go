package service

import (
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestDirectoryScope(t *testing.T) {
	for _, dir := range []string{"", "..", "/", "/proc", "/sys/kernel", "/dev/null", "/run", "/var/lib", "/etc", "/etc/thebackup", "/var/lib/thebackup/data", "/srv/../etc", "/srv/data/repo", "/srv/data"} {
		if system.ValidDirectory(dir, "/srv/data/repo") == nil {
			t.Errorf("allowed %s", dir)
		}
	}
	testkit.Must(t, system.ValidDirectory("/srv/reports", "sftp:lab:/backups/reports"))
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "reports"}, Directory: "/srv/reports"}, Work: t.TempDir()}
	if r.Role(1001) != "" || r.Role(0) != "Administrator" {
		t.Fatal("directory visibility")
	}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	if tenant.request(Request{Action: "copy", Path: "homedir"}, 0, "Administrator", time.Now()) != refuse.Denied {
		t.Fatal("directory delivered to account")
	}
}
