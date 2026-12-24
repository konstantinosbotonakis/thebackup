package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sampleHook() hookDefinition {
	return hookDefinition{ID: token(), Name: "Export metrics", Script: "metrics.sh", Runner: token(), SHA256: token(), Event: "backup", When: "after", Timeout: 30, Fields: []string{"point", "size"}}
}
func TestHookPolicy(t *testing.T) {
	h := sampleHook()
	if !h.valid() {
		t.Fatal("valid hook rejected")
	}
	for _, edit := range []func(*hookDefinition){
		func(h *hookDefinition) { h.Name = "bad\ntext" },
		func(h *hookDefinition) { h.Name = "bad\u202e" },
		func(h *hookDefinition) { h.Script = "/bin/sh" },
		func(h *hookDefinition) { h.Script = "../relative" },
		func(h *hookDefinition) { h.Script = "subdir/run" },
		func(h *hookDefinition) { h.Script = "command arg" },
		func(h *hookDefinition) { h.Script = "-option" },
		func(h *hookDefinition) { h.When = "during" },
		func(h *hookDefinition) { h.Event = "preview" },
		func(h *hookDefinition) { h.Timeout = 0 },
		func(h *hookDefinition) { h.Timeout = 121 },
		func(h *hookDefinition) { h.SHA256 = "unchecked" },
		func(h *hookDefinition) { h.Fields = []string{"path"} },
		func(h *hookDefinition) { h.Fields = []string{"point", "point"} },
		func(h *hookDefinition) { h.PlanID = "default"; h.Event = "restore" },
		func(h *hookDefinition) { h.Account = "alice" },
		func(h *hookDefinition) { h.Binding = token() },
	} {
		other := h
		edit(&other)
		if other.valid() {
			t.Fatal("accepted invalid hook")
		}
	}
	for _, action := range []string{"saveHook", "removeHook", "disableHook", "hooks"} {
		if _, err := new(Service).dispatch(t.Context(), Request{Action: action}, 1010); err != denied {
			t.Fatal(action)
		}
	}
}

func TestHookEditorAndBinding(t *testing.T) {
	h := sampleHook()
	h.ID = ""
	h.Account = "alice"
	h.Binding = token()
	h.PlanID = token()
	v := hookView{Programs: map[string]string{h.Script: h.SHA256}, Runner: h.Runner, Targets: []hookTarget{{"alice", h.Binding, map[string]string{h.PlanID: "Site"}}}}
	q := Request{Action: "saveHook", Hook: &h}
	book, err := (hookBook{}).change(q, v)
	must(t, err)
	if _, err = book.change(q, v); err != hookChanged {
		t.Fatal("lost update")
	}
	q.Approval = book.Revision
	if _, err = book.change(q, v); err != hookInvalid {
		t.Fatal("duplicate name")
	}
	stored := book.Items[0]
	if !stored.matches(Repository{Account: Account{ID: h.Binding, Identity: Identity{Name: "alice"}}}, Job{Action: "scheduled", PlanID: h.PlanID}) {
		t.Fatal("scheduled selection")
	}
	if stored.matches(Repository{Account: Account{ID: token(), Identity: Identity{Name: "alice"}}}, Job{Action: "backup", PlanID: h.PlanID}) {
		t.Fatal("matched replacement repository")
	}
	v.Programs[h.Script] = token()
	if _, err = book.change(q, v); err != hookChanged {
		t.Fatal("substituted executable")
	}
	v.Programs = nil
	q.Action = "disableHook"
	q.Hook = &hookDefinition{ID: stored.ID}
	disabled, err := book.change(q, v)
	must(t, err)
	if !disabled.Items[0].Disabled || book.Items[0].Disabled {
		t.Fatal("disable changed live reader")
	}
	q.Action, q.Approval = "removeHook", disabled.Revision
	empty, err := disabled.change(q, v)
	must(t, err)
	if len(empty.Items) != 0 || !empty.valid() {
		t.Fatal("last removal")
	}
}

func TestHookSelectionAndPrivacy(t *testing.T) {
	for action, event := range map[string]string{
		"backup": "backup", "scheduled": "backup", "restoreMissing": "restore", "copy": "restore", "applyFiles": "restore", "undoFiles": "restore", "restoreDatabase": "restore", "restoreMail": "restore", "restoreFTP": "restore", "undoSSL": "restore", "restoreCron": "restore", "undoDNS": "restore", "restoreForwarders": "restore", "restoreMailbox": "restore",
		"download": "download", "downloadDatabase": "download", "downloadArchive": "download", "index": "index", "sync": "sync", "compact": "compact", "check": "check", "prepareMail": "", "previewFiles": "", "fetch": "",
	} {
		if (Job{Action: action}).hookEvent() != event {
			t.Fatal(action)
		}
	}
	h := sampleHook()
	j := Job{ID: token(), PlanID: token(), Point: token(), Action: "restoreDatabase", Attempt: 1, State: "Completed", Path: "private", MessageKey: "private", CleanupUser: "private", Target: "private", PlanName: "private", Problem: "private", Started: time.Now(), Finished: time.Now()}
	h.Event = "restore"
	points := []Point{{ID: j.Point, Files: 2, Bytes: 3}}
	for _, fields := range [][]string{nil, {"plan", "point", "timing", "size"}} {
		h.Fields = fields
		p := h.payload("alice", j, points)
		data, err := json.Marshal(p)
		must(t, err)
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
	b := hookBook{Revision: token(), Items: []hookDefinition{h}}
	r := Repository{Work: t.TempDir()}
	j := Job{ID: token(), Action: "backup", Attempt: 1, State: "Completed", Finished: time.Now()}
	if !b.selectHooks(r, &j) || !j.afterPending() {
		t.Fatal("no pending notification")
	}
	tenant := &Tenant{repo: r, state: State{Jobs: []Job{j}}}
	items := queueItems(map[string]*Tenant{"alice": tenant}, time.Now())
	if len(items) != 1 || items[0].Job.Stage != "afterHook" || items[0].Job.ready(time.Now()) {
		t.Fatal("worker slot missing")
	}
	must(t, tenant.save(tenant.state))
	reopened, err := openTenant(r)
	must(t, err)
	restored := reopened.view().Jobs[0]
	if restored.State != "Completed" || restored.Hooks[0].Status != "Interrupted" || restored.afterPending() {
		t.Fatal("interruption lost primary outcome")
	}
	b.Items[0].Disabled = true
	err = runHooks(context.Background(), r, &j, nil, "after", func() (hookBook, error) { return b, nil }, tenant.recordAfterHooks)
	if err != hookBlocked || j.Hooks[0].Status != "Changed" || tenant.view().Jobs[0].State != "Completed" {
		t.Fatal("stale definition triggered")
	}
}

func TestHookVaultImport(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned local fixture")
	}
	src, dst := t.TempDir(), t.TempDir()
	b := hookBook{Revision: token(), Items: []hookDefinition{sampleHook()}}
	must(t, writeJSON(filepath.Join(src, hookFile), b))
	must(t, importHooks(src, dst))
	restored, err := loadHooks(dst)
	must(t, err)
	if restored.Revision == b.Revision || !restored.Items[0].Disabled || restored.Items[0].SHA256 != b.Items[0].SHA256 {
		t.Fatal("unsafe registration import")
	}
	b.Items[0].Script = "/bin/sh"
	must(t, writeJSON(filepath.Join(src, hookFile), b))
	if importHooks(src, dst) != invalid {
		t.Fatal("unsafe registration accepted")
	}
}
