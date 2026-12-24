package main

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
)

func TestFTPIdentityAndQuota(t *testing.T) {
	if !ftpLogin("deploy.team-2@shop.test", "alice") {
		t.Fatal("valid login rejected")
	}
	for _, name := range []string{"alice", "root@shop.test", "alice@shop.test", "anonymous@shop.test", "ftp@shop.test", "alice_logs@shop.test", "bad.name.@shop.test", "u@shop.test@other.test", "u../a@shop.test", "--flags@shop.test"} {
		if ftpLogin(name, "alice") {
			t.Fatal("invalid username allowed", name)
		}
	}
	for _, folder := range []string{"", ".", "..", "/home/bob", "uploads/../bob", "mail", "etc/test", "ssl/keys", "foo//test", "x/ .hidden", "project/.ssh", "public_html\nalias", "dir\x00x", "weird\u202ename", "dir\\..\\x"} {
		if ftpFolder(folder) {
			t.Error("allowed folder", folder)
		}
	}
	for value, want := range map[string]int{"0": 0, "0.00": 0, "120.00": 120, "unlimited": 0, "250": 250} {
		if got, ok := ftpQuota(value); !ok || got != want {
			t.Fatal(value)
		}
	}
	for _, value := range []string{"-1", "0.01", "12.50", "unlimited ", "", "3 GB", "20000000000", "1e3"} {
		if _, ok := ftpQuota(value); ok {
			t.Fatal("quota converted incorrectly", value)
		}
	}
}

func TestFTPArchivePasswordBinding(t *testing.T) {
	login := "team@example.test"
	idx := ftpIndex{1, Identity{Name: "alice", UID: 1020, GID: 1021, Home: "/home/alice"}, []ftpAccount{{login, "incoming", 50}}}
	// A synthetic format fixture. Real FTPS authentication runs only in Docker.
	fixture := "$6$example$" + strings.Repeat("x", 86)
	record := login + ":" + fixture + ":1020:1021::/home/alice/incoming:/bin/false\n"
	if string(idx.savedPasswords([]byte(record))[login]) != fixture {
		t.Fatal("compatible record not recognized")
	}
	for _, s := range []string{record + record, record + login + ":!\n", strings.Replace(record, "1020", "1022", 1), strings.Replace(record, "1021", "1022", 1), strings.Replace(record, "incoming", "private", 1), strings.Replace(record, "$6$", "!$6$", 1), strings.Replace(record, "$6$", "$1$", 1), strings.Replace(record, "@example", "@other", 1)} {
		if len(idx.savedPasswords([]byte(s))) != 0 {
			t.Fatal("ambiguous or mismatched credential accepted")
		}
	}
	b, err := json.Marshal(idx)
	must(t, err)
	if bytes.Contains(b, []byte(fixture)) {
		t.Fatal("credential included in inventory")
	}
}

func ftpTestRepo(t *testing.T) Repository {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	must(t, os.MkdirAll(filepath.Join(home, "public_html", "files"), 0700))
	return Repository{Account: Account{ID: token(), Identity: Identity{Name: "alice", UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Home: home}}, Work: t.TempDir()}
}

func TestFTPPreviewAndDirectoryIdentity(t *testing.T) {
	repo := ftpTestRepo(t)
	quota := 1
	server := ftpServer{Name: "pure-ftpd"}
	server.Supports.Quota = &quota
	live := ftpLive{server, map[string]bool{"shop.test": true}, map[string]ftpAccount{}}
	saved := ftpAccount{"publish@shop.test", "public_html/files", 200}
	point := token()
	preview := func() ftpChange { return repo.compareFTP(live, 25, point, saved, []byte("synthetic")) }
	c := preview()
	if !c.CanKeepPassword || c.Issue != "" || c.Current != nil {
		t.Fatal("unavailable missing account")
	}
	choice := &ftpSelection{Revision: c.Revision, Confirm: true, KeepPassword: true}
	must(t, c.approve(choice))
	if c.approve(&ftpSelection{Revision: c.Revision}) != denied {
		t.Fatal("missing confirmation")
	}
	if repo.compareFTP(live, 0, point, saved, c.hash).approve(choice) != ftpChanged {
		t.Fatal("caller changed")
	}
	b, err := json.Marshal(c)
	must(t, err)
	if bytes.Contains(b, []byte("synthetic")) {
		t.Fatal("private material in response")
	}
	original := filepath.Join(repo.Home, "public_html", "files")
	must(t, os.Chmod(filepath.Dir(original), 0777))
	if preview().Issue == "" {
		t.Fatal("world-writable parent allowed")
	}
	must(t, os.Chmod(filepath.Dir(original), 0700))
	backup := original + ".moved"
	must(t, os.Rename(original, backup))
	must(t, os.Mkdir(original, 0700))
	if preview().approve(choice) != ftpChanged {
		t.Fatal("directory substitution missed")
	}
	must(t, os.Rename(filepath.Join(repo.Home, "public_html"), filepath.Join(repo.Home, "saved")))
	must(t, os.Symlink(filepath.Join(repo.Home, "saved"), filepath.Join(repo.Home, "public_html")))
	if preview().Issue == "" {
		t.Fatal("followed a parent symlink")
	}
}

func TestFTPExistingAndProtected(t *testing.T) {
	repo := ftpTestRepo(t)
	supported := 1
	live := ftpLive{ftpServer{reserved: map[string]bool{}}, map[string]bool{"shop.test": true}, map[string]ftpAccount{}}
	live.server.Supports.Quota = &supported
	saved := ftpAccount{"publish@shop.test", "public_html/files", 0}
	review := func() ftpChange { return repo.compareFTP(live, 20, "point", saved, []byte("synthetic")) }
	live.users[saved.Login] = saved
	if review().Issue != "Already matches" {
		t.Fatal("replaced existing login")
	}
	live.users[saved.Login] = ftpAccount{saved.Login, saved.Folder, 100}
	c := review()
	if c.Issue != "" || c.CanKeepPassword || c.approve(&ftpSelection{c.Revision, true, true}) != denied {
		t.Fatal("password change on existing account")
	}
	for _, quota := range []int{unknownFTPQuota, noFTPQuota} {
		saved.QuotaMB = quota
		if review().Issue == "" {
			t.Fatal("quota would be silently changed")
		}
	}
	saved.QuotaMB = 10
	live.server.reserved[saved.Login] = true
	if review().Issue == "" {
		t.Fatal("managed account changed")
	}
	delete(live.server.reserved, saved.Login)
	delete(live.domains, "shop.test")
	if review().Issue == "" {
		t.Fatal("foreign domain")
	}
}

func TestFTPPolicyHistoryAndFailure(t *testing.T) {
	repo := ftpTestRepo(t)
	repo.UID = 1001
	tenant, err := openTenant(repo)
	must(t, err)
	point := Point{ID: token(), FTPIndex: true, Partial: true, Parts: []string{"ftp"}}
	tenant.state.Points = []Point{point}
	now := time.Now()
	if tenant.ftpAccess(1001, tenant.state) || len(tenant.visiblePoints(1001, tenant.state)) > 0 {
		t.Fatal("default enabled")
	}
	must(t, tenant.request(Request{Action: "policy", FTPRecovery: true}, 0, "Administrator", now))
	s := tenant.view()
	if !tenant.ftpAccess(1001, s) || len(tenant.visiblePoints(1001, s)) != 1 || tenant.ftpAccess(42, s) || len(tenant.visiblePoints(42, s)) != 0 {
		t.Fatal("permission isolation")
	}
	p := portable(s)
	if !p.resume(now, nil, token()).FTPRecovery || p.validate(Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("incorrect vault policy")
	}
	var q Request
	for _, field := range []string{"Folder", "QuotaMB", "Password", "pass_hash"} {
		if readJSON(strings.NewReader(fmt.Sprintf("{\"Action\":\"restoreFTP\",\"FTP\":{\"%s\":\"unexpected\"}}", field)), &q) == nil {
			t.Fatal("client override accepted", field)
		}
	}
	j := Job{ID: token(), Action: "restoreFTP", State: "Completed", UID: 1001, Finished: now, FTPUndoHash: token()}
	tenant.state.Jobs = []Job{j}
	must(t, os.WriteFile(filepath.Join(repo.Work, "ftpundo-"+j.ID), []byte("{}"), 0600))
	_, err = tenant.ftpUndo(tenant.state, j.ID, 1001, now)
	must(t, err)
	if _, err = tenant.ftpUndo(tenant.state, j.ID, 0, now); err == nil {
		t.Fatal("wrong actor")
	}
	if _, err = tenant.ftpUndo(tenant.state, j.ID, 1001, now.Add(ftpUndoLifetime)); err == nil {
		t.Fatal("expired undo")
	}
	tenant.expire(now.Add(2 * ftpUndoLifetime))
	if _, err = tenant.ftpUndo(tenant.state, j.ID, 1001, now); err == nil {
		t.Fatal("retained undo")
	}
	j.outcome(now, context.Canceled, ftpUnverified)
	if j.State != "Partial" || !j.Unconfirmed {
		t.Fatal("ambiguous outcome hidden")
	}
}

func TestFTPInventoryTag(t *testing.T) {
	for _, tags := range [][]string{{"account"}, {"directory", "tb-ftp:1"}, {"account", "tb-ftp:1"}} {
		var point Point
		must(t, point.readTags(tags))
		if point.FTPIndex != (len(tags) == 2 && tags[0] == "account") {
			t.Fatal("incorrect FTP availability")
		}
	}
}
