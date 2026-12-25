package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/ftp"
	"thebackup/internal/job"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func ftpTestRepo(t *testing.T) storage.Repository {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	testkit.Must(t, err)
	testkit.Must(t, os.MkdirAll(filepath.Join(home, "public_html", "files"), 0700))
	return storage.Repository{Account: account.Account{ID: system.Token(), Identity: account.Identity{Name: "alice", UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Home: home}}, Work: t.TempDir()}
}

func TestFTPPreviewAndDirectoryIdentity(t *testing.T) {
	repo := ftpTestRepo(t)
	quota := 1
	server := ftp.Server{Name: "pure-ftpd"}
	server.Supports.Quota = &quota
	live := ftp.Live{Server: server, Domains: map[string]bool{"shop.test": true}, Users: map[string]ftp.Account{}}
	saved := ftp.Account{Login: "publish@shop.test", Folder: "public_html/files", QuotaMB: 200}
	point := system.Token()
	preview := func() ftp.Change { return ftp.CompareFTP(repo, live, 25, point, saved, []byte("synthetic")) }
	c := preview()
	if !c.CanKeepPassword || c.Issue != "" || c.Current != nil {
		t.Fatal("unavailable missing account")
	}
	choice := &job.FTPSelection{Revision: c.Revision, Confirm: true, KeepPassword: true}
	testkit.Must(t, c.Approve(choice))
	if c.Approve(&job.FTPSelection{Revision: c.Revision}) != refuse.Denied {
		t.Fatal("missing confirmation")
	}
	if ftp.CompareFTP(repo, live, 0, point, saved, c.Hash).Approve(choice) != ftp.Changed {
		t.Fatal("caller changed")
	}
	b, err := json.Marshal(c)
	testkit.Must(t, err)
	if bytes.Contains(b, []byte("synthetic")) {
		t.Fatal("private material in response")
	}
	original := filepath.Join(repo.Home, "public_html", "files")
	testkit.Must(t, os.Chmod(filepath.Dir(original), 0777))
	if preview().Issue == "" {
		t.Fatal("world-writable parent allowed")
	}
	testkit.Must(t, os.Chmod(filepath.Dir(original), 0700))
	backup := original + ".moved"
	testkit.Must(t, os.Rename(original, backup))
	testkit.Must(t, os.Mkdir(original, 0700))
	if preview().Approve(choice) != ftp.Changed {
		t.Fatal("directory substitution missed")
	}
	testkit.Must(t, os.Rename(filepath.Join(repo.Home, "public_html"), filepath.Join(repo.Home, "saved")))
	testkit.Must(t, os.Symlink(filepath.Join(repo.Home, "saved"), filepath.Join(repo.Home, "public_html")))
	if preview().Issue == "" {
		t.Fatal("followed a parent symlink")
	}
}

func TestFTPExistingAndProtected(t *testing.T) {
	repo := ftpTestRepo(t)
	supported := 1
	live := ftp.Live{Server: ftp.Server{Reserved: map[string]bool{}}, Domains: map[string]bool{"shop.test": true}, Users: map[string]ftp.Account{}}
	live.Server.Supports.Quota = &supported
	saved := ftp.Account{Login: "publish@shop.test", Folder: "public_html/files", QuotaMB: 0}
	review := func() ftp.Change { return ftp.CompareFTP(repo, live, 20, "point", saved, []byte("synthetic")) }
	live.Users[saved.Login] = saved
	if review().Issue != "Already matches" {
		t.Fatal("replaced existing login")
	}
	live.Users[saved.Login] = ftp.Account{Login: saved.Login, Folder: saved.Folder, QuotaMB: 100}
	c := review()
	if c.Issue != "" || c.CanKeepPassword || c.Approve(&job.FTPSelection{Revision: c.Revision, Confirm: true, KeepPassword: true}) != refuse.Denied {
		t.Fatal("password change on existing account")
	}
	for _, quota := range []int{ftp.UnknownFTPQuota, ftp.NoFTPQuota} {
		saved.QuotaMB = quota
		if review().Issue == "" {
			t.Fatal("quota would be silently changed")
		}
	}
	saved.QuotaMB = 10
	live.Server.Reserved[saved.Login] = true
	if review().Issue == "" {
		t.Fatal("managed account changed")
	}
	delete(live.Server.Reserved, saved.Login)
	delete(live.Domains, "shop.test")
	if review().Issue == "" {
		t.Fatal("foreign domain")
	}
}

func TestFTPPolicyHistoryAndFailure(t *testing.T) {
	repo := ftpTestRepo(t)
	repo.UID = 1001
	tenant, err := openTenant(repo)
	testkit.Must(t, err)
	point := storage.Point{ID: system.Token(), FTPIndex: true, Partial: true, Parts: []string{"ftp"}}
	tenant.state.Points = []storage.Point{point}
	now := time.Now()
	if tenant.ftpAccess(1001, tenant.state) || len(tenant.visiblePoints(1001, tenant.state)) > 0 {
		t.Fatal("default enabled")
	}
	testkit.Must(t, tenant.request(Request{Action: "policy", FTPRecovery: true}, 0, "Administrator", now))
	s := tenant.view()
	if !tenant.ftpAccess(1001, s) || len(tenant.visiblePoints(1001, s)) != 1 || tenant.ftpAccess(42, s) || len(tenant.visiblePoints(42, s)) != 0 {
		t.Fatal("permission isolation")
	}
	p := job.Portable(s)
	if !recovery.Resume(p, now, nil, system.Token()).FTPRecovery || p.Validate(account.Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("incorrect vault policy")
	}
	var q Request
	for _, field := range []string{"Folder", "QuotaMB", "Password", "pass_hash"} {
		if system.ReadJSON(strings.NewReader(fmt.Sprintf("{\"Action\":\"restoreFTP\",\"FTP\":{\"%s\":\"unexpected\"}}", field)), &q) == nil {
			t.Fatal("client override accepted", field)
		}
	}
	j := job.Job{ID: system.Token(), Action: "restoreFTP", State: "Completed", UID: 1001, Finished: now, FTPUndoHash: system.Token()}
	tenant.state.Jobs = []job.Job{j}
	testkit.Must(t, os.WriteFile(filepath.Join(repo.Work, "ftpundo-"+j.ID), []byte("{}"), 0600))
	_, err = tenant.ftpUndo(tenant.state, j.ID, 1001, now)
	testkit.Must(t, err)
	if _, err = tenant.ftpUndo(tenant.state, j.ID, 0, now); err == nil {
		t.Fatal("wrong actor")
	}
	if _, err = tenant.ftpUndo(tenant.state, j.ID, 1001, now.Add(ftp.UndoLifetime)); err == nil {
		t.Fatal("expired undo")
	}
	tenant.expire(now.Add(2 * ftp.UndoLifetime))
	if _, err = tenant.ftpUndo(tenant.state, j.ID, 1001, now); err == nil {
		t.Fatal("retained undo")
	}
	outcome(&j, now, context.Canceled, ftp.Unverified)
	if j.State != "Partial" || !j.Unconfirmed {
		t.Fatal("ambiguous outcome hidden")
	}
}
