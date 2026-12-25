package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/dns"
	"thebackup/internal/job"
	"thebackup/internal/recovery"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestDNSRecoveryPolicyAndHistory(t *testing.T) {
	now := time.Now()
	id := system.Token()
	tenant := &Tenant{repo: storage.Repository{Account: account.Account{Identity: account.Identity{UID: 20}}, Work: t.TempDir()}, state: job.State{Points: []storage.Point{{ID: system.Token(), Partial: true, Parts: []string{"dns"}}}}}
	if tenant.dnsAccess(20, tenant.state) || len(tenant.visiblePoints(20, tenant.state)) != 0 {
		t.Fatal("access enabled initially")
	}
	tenant.state.DNSRecovery = true
	if len(tenant.visiblePoints(20, tenant.state)) != 1 || tenant.dnsAccess(21, tenant.state) {
		t.Fatal("reseller isolation")
	}
	p := job.Portable(tenant.state)
	if !recovery.Resume(p, now, nil, system.Token()).DNSRecovery || p.Validate(account.Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("portable policy mismatch")
	}
	j := job.Job{ID: id, Action: "restoreDNS", UID: 20, State: "Completed", Finished: now}
	tenant.state.Jobs = []job.Job{j}
	testkit.Must(t, os.WriteFile(filepath.Join(tenant.repo.Work, "dnsundo-"+id), []byte("{}"), 0600))
	if _, err := tenant.dnsUndo(tenant.state, id, 0, now); err == nil {
		t.Fatal("other actor accepted")
	}
	if _, err := tenant.dnsUndo(tenant.state, id, 20, now.Add(dns.UndoLifetime)); err == nil {
		t.Fatal("expired undo")
	}
	_, err := tenant.dnsUndo(tenant.state, id, 20, now)
	testkit.Must(t, err)
	tenant.expire(now.Add(2 * dns.UndoLifetime))
	if _, err := tenant.dnsUndo(tenant.state, id, 20, now); err == nil {
		t.Fatal("stale undo material")
	}
	outcome(&j, now, context.Canceled, dns.Unverified)
	if j.State != "Partial" || !j.Unconfirmed {
		t.Fatal("unknown write hidden")
	}
}

func TestDNSConcurrentPreview(t *testing.T) {
	tenant, err := openTenant(storage.Repository{Work: t.TempDir()})
	testkit.Must(t, err)
	if !tenant.beginRead(t.Context(), "zones") {
		t.Fatal("first read failed")
	}
	ready := make(chan bool, 1)
	go func() { ready <- tenant.beginRead(t.Context(), "dnsReview") }()
	until := time.Now().Add(time.Second)
	for !tenant.previewWaiting.Load() && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if !tenant.previewWaiting.Load() || tenant.beginRead(t.Context(), "zones") || tenant.beginRead(t.Context(), "restoreDNS") {
		t.Fatal("unbounded waiting")
	}
	<-tenant.browsing
	if !<-ready {
		t.Fatal("second preview should proceed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if tenant.beginRead(ctx, "dnsReview") || tenant.previewWaiting.Load() {
		t.Fatal("cancelled reader stayed in queue")
	}
	<-tenant.browsing
}
