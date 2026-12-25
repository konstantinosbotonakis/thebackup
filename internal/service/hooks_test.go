package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func sampleHook() hooks.Definition {
	return hooks.Definition{ID: system.Token(), Name: "Export metrics", Script: "metrics.sh", Runner: system.Token(), SHA256: system.Token(), Event: "backup", When: "after", Timeout: 30, Fields: []string{"point", "size"}}
}
func TestHookPolicy(t *testing.T) {
	h := sampleHook()
	if !h.Valid() {
		t.Fatal("valid hook rejected")
	}
	for _, edit := range []func(*hooks.Definition){
		func(h *hooks.Definition) { h.Name = "bad\ntext" },
		func(h *hooks.Definition) { h.Name = "bad\u202e" },
		func(h *hooks.Definition) { h.Script = "/bin/sh" },
		func(h *hooks.Definition) { h.Script = "../relative" },
		func(h *hooks.Definition) { h.Script = "subdir/run" },
		func(h *hooks.Definition) { h.Script = "command arg" },
		func(h *hooks.Definition) { h.Script = "-option" },
		func(h *hooks.Definition) { h.When = "during" },
		func(h *hooks.Definition) { h.Event = "preview" },
		func(h *hooks.Definition) { h.Timeout = 0 },
		func(h *hooks.Definition) { h.Timeout = 121 },
		func(h *hooks.Definition) { h.SHA256 = "unchecked" },
		func(h *hooks.Definition) { h.Fields = []string{"path"} },
		func(h *hooks.Definition) { h.Fields = []string{"point", "point"} },
		func(h *hooks.Definition) { h.PlanID = "default"; h.Event = "restore" },
		func(h *hooks.Definition) { h.Account = "alice" },
		func(h *hooks.Definition) { h.Binding = system.Token() },
	} {
		other := h
		edit(&other)
		if other.Valid() {
			t.Fatal("accepted invalid hook")
		}
	}
	for _, action := range []string{"saveHook", "removeHook", "disableHook", "hooks"} {
		if _, err := new(Service).dispatch(t.Context(), Request{Action: action}, 1010); err != refuse.Denied {
			t.Fatal(action)
		}
	}
}

func TestHookEditorAndBinding(t *testing.T) {
	h := sampleHook()
	h.ID = ""
	h.Account = "alice"
	h.Binding = system.Token()
	h.PlanID = system.Token()
	v := hooks.View{Programs: map[string]string{h.Script: h.SHA256}, Runner: h.Runner, Targets: []hooks.Target{{Account: "alice", Binding: h.Binding, Plans: map[string]string{h.PlanID: "Site"}}}}
	q := Request{Action: "saveHook", Hook: &h}
	book, err := hookBookChange((hooks.Book{}), q, v)
	testkit.Must(t, err)
	if _, err = hookBookChange(book, q, v); err != hooks.Changed {
		t.Fatal("lost update")
	}
	q.Approval = book.Revision
	if _, err = hookBookChange(book, q, v); err != hooks.Invalid {
		t.Fatal("duplicate name")
	}
	stored := book.Items[0]
	if !stored.Matches(storage.Repository{Account: account.Account{ID: h.Binding, Identity: account.Identity{Name: "alice"}}}, job.Job{Action: "scheduled", PlanID: h.PlanID}) {
		t.Fatal("scheduled selection")
	}
	if stored.Matches(storage.Repository{Account: account.Account{ID: system.Token(), Identity: account.Identity{Name: "alice"}}}, job.Job{Action: "backup", PlanID: h.PlanID}) {
		t.Fatal("matched replacement repository")
	}
	v.Programs[h.Script] = system.Token()
	if _, err = hookBookChange(book, q, v); err != hooks.Changed {
		t.Fatal("substituted executable")
	}
	v.Programs = nil
	q.Action = "disableHook"
	q.Hook = &hooks.Definition{ID: stored.ID}
	disabled, err := hookBookChange(book, q, v)
	testkit.Must(t, err)
	if !disabled.Items[0].Disabled || book.Items[0].Disabled {
		t.Fatal("disable changed live reader")
	}
	q.Action, q.Approval = "removeHook", disabled.Revision
	empty, err := hookBookChange(disabled, q, v)
	testkit.Must(t, err)
	if len(empty.Items) != 0 || !empty.Valid() {
		t.Fatal("last removal")
	}
}

func TestHookSelectionAndPrivacy(t *testing.T) {
	for action, event := range map[string]string{
		"backup": "backup", "scheduled": "backup", "restoreMissing": "restore", "copy": "restore", "applyFiles": "restore", "undoFiles": "restore", "restoreDatabase": "restore", "restoreMail": "restore", "restoreFTP": "restore", "undoSSL": "restore", "restoreCron": "restore", "undoDNS": "restore", "restoreForwarders": "restore", "restoreMailbox": "restore",
		"download": "download", "downloadDatabase": "download", "downloadArchive": "download", "index": "index", "sync": "sync", "compact": "compact", "check": "check", "prepareMail": "", "previewFiles": "", "fetch": "",
	} {
		if hooks.Event((job.Job{Action: action})) != event {
			t.Fatal(action)
		}
	}
	h := sampleHook()
	j := job.Job{ID: system.Token(), PlanID: system.Token(), Point: system.Token(), Action: "restoreDatabase", Attempt: 1, State: "Completed", Path: "private", MessageKey: "private", CleanupUser: "private", Target: "private", PlanName: "private", Problem: "private", Started: time.Now(), Finished: time.Now()}
	h.Event = "restore"
	points := []storage.Point{{ID: j.Point, Files: 2, Bytes: 3}}
	for _, fields := range [][]string{nil, {"plan", "point", "timing", "size"}} {
		h.Fields = fields
		p := h.Payload("alice", j, points)
		data, err := json.Marshal(p)
		testkit.Must(t, err)
		if strings.Contains(string(data), "private") || (fields != nil) != (p.Bytes != nil && p.Files != nil && p.PlanID == j.PlanID && p.PointID == j.Point && !p.Finished.IsZero()) {
			t.Fatal("unexpected data in payload")
		}
		if fields == nil && (p.PlanID != "" || p.PointID != "" || p.Files != nil || p.Bytes != nil || !p.Started.IsZero() || !p.Finished.IsZero()) {
			t.Fatal("optional field leaked")
		}
	}
}

func TestHookInterruptionAndDrift(t *testing.T) {
	h := sampleHook()
	b := hooks.Book{Revision: system.Token(), Items: []hooks.Definition{h}}
	r := storage.Repository{Work: t.TempDir()}
	j := job.Job{ID: system.Token(), Action: "backup", Attempt: 1, State: "Completed", Finished: time.Now()}
	if !b.SelectHooks(r, &j) || !hooks.AfterPending(j) {
		t.Fatal("no pending notification")
	}
	tenant := &Tenant{repo: r, state: job.State{Jobs: []job.Job{j}}}
	items := queueItems(map[string]*Tenant{"alice": tenant}, time.Now())
	if len(items) != 1 || items[0].Job.Stage != "afterHook" || ready(items[0].Job, time.Now()) {
		t.Fatal("worker slot missing")
	}
	testkit.Must(t, tenant.save(tenant.state))
	reopened, err := openTenant(r)
	testkit.Must(t, err)
	restored := reopened.view().Jobs[0]
	if restored.State != "Completed" || restored.Hooks[0].Status != "Interrupted" || hooks.AfterPending(restored) {
		t.Fatal("interruption lost primary outcome")
	}
	b.Items[0].Disabled = true
	err = hooks.RunHooks(context.Background(), r, &j, nil, "after", func() (hooks.Book, error) { return b, nil }, tenant.recordAfterHooks)
	if err != hooks.Blocked || j.Hooks[0].Status != "Changed" || tenant.view().Jobs[0].State != "Completed" {
		t.Fatal("stale definition triggered")
	}
}

func TestHookVaultImport(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned local fixture")
	}
	src, dst := t.TempDir(), t.TempDir()
	b := hooks.Book{Revision: system.Token(), Items: []hooks.Definition{sampleHook()}}
	testkit.Must(t, system.WriteJSON(filepath.Join(src, hooks.File), b))
	testkit.Must(t, hooks.ImportHooks(src, dst))
	restored, err := hooks.LoadHooks(dst)
	testkit.Must(t, err)
	if restored.Revision == b.Revision || !restored.Items[0].Disabled || restored.Items[0].SHA256 != b.Items[0].SHA256 {
		t.Fatal("unsafe registration import")
	}
	b.Items[0].Script = "/bin/sh"
	testkit.Must(t, system.WriteJSON(filepath.Join(src, hooks.File), b))
	if hooks.ImportHooks(src, dst) != refuse.Invalid {
		t.Fatal("unsafe registration accepted")
	}
}
