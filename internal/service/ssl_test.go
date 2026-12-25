package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/recovery"
	"thebackup/internal/ssl"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestSSLAdmission(t *testing.T) {
	tenant, err := openTenant(storage.Repository{Account: account.Account{Identity: account.Identity{UID: 20}}, Work: t.TempDir()})
	testkit.Must(t, err)
	now := time.Now()
	point := storage.Point{ID: system.Token(), Partial: true, Parts: []string{"ssl"}}
	tenant.state.Points = []storage.Point{point}
	if tenant.sslAccess(20, tenant.state) || len(tenant.visiblePoints(20, tenant.state)) > 0 {
		t.Fatal("enabled by default")
	}
	testkit.Must(t, tenant.request(Request{Action: "policy", SSLRecovery: true}, 0, "Administrator", now))
	s := tenant.view()
	if !tenant.sslAccess(20, s) || tenant.sslAccess(21, s) || len(tenant.visiblePoints(20, s)) != 1 || len(tenant.visiblePoints(21, s)) != 0 {
		t.Fatal("reseller isolation")
	}
	p := job.Portable(s)
	if !recovery.Resume(p, now, nil, system.Token()).SSLRecovery || p.Validate(account.Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("incorrect portable policy")
	}
	var q Request
	if system.ReadJSON(strings.NewReader("{\"Action\":\"restoreSSL\",\"SSL\":{\"Key\":\"unexpected\"}}"), &q) == nil {
		t.Fatal("client private key accepted")
	}
	j := job.Job{ID: system.Token(), Action: "restoreSSL", State: "Completed", UID: 20, SSLUndoHash: system.Token(), Finished: now}
	tenant.state.Jobs = []job.Job{j}
	testkit.Must(t, os.WriteFile(filepath.Join(tenant.repo.Work, "sslundo-"+j.ID), []byte("{}"), 0600))
	_, err = tenant.sslUndo(tenant.state, j.ID, 20, now)
	testkit.Must(t, err)
	if _, err = tenant.sslUndo(tenant.state, j.ID, 0, now); err == nil {
		t.Fatal("different actor allowed")
	}
	if _, err = tenant.sslUndo(tenant.state, j.ID, 20, now.Add(ssl.UndoLifetime)); err == nil {
		t.Fatal("expired undo allowed")
	}
	tenant.expire(now.Add(2 * ssl.UndoLifetime))
	if _, err = tenant.sslUndo(tenant.state, j.ID, 20, now); err == nil {
		t.Fatal("expired undo retained")
	}
	outcome(&j, now, context.Canceled, ssl.Unverified)
	if j.State != "Partial" || !j.Unconfirmed {
		t.Fatal("unknown installation hidden")
	}
}
