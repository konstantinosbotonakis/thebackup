package service

import (
	"testing"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestTimedProtection(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 30, 0, 0, time.FixedZone("local", 7200))
	point := system.Token()
	tenant := &Tenant{repo: storage.Repository{Work: t.TempDir()}, state: job.State{Points: []storage.Point{{ID: point}}}}
	q := Request{Action: "annotate", ID: point, PinDays: 2, Annotation: plan.Annotation{Pinned: true, Note: "keep this"}}
	if err := tenant.request(q, 123, "Account", now); err != refuse.Denied {
		t.Fatal("customer changed a protection")
	}
	testkit.Must(t, tenant.request(q, 0, "Administrator", now))
	a := tenant.state.Notes[point]
	if !a.Until.Equal(now.Add(48*time.Hour)) || a.Until.Location() != time.UTC {
		t.Fatal(a)
	}
	if !tenant.state.RetentionNotes(a.Until.Add(-1))[point].Pinned {
		t.Fatal("protection released early")
	}
	if got := tenant.state.RetentionNotes(a.Until)[point]; got.Pinned || !got.Until.IsZero() || got.Note != "keep this" {
		t.Fatal(got)
	}
	if !tenant.state.Notes[point].Pinned {
		t.Fatal("preview edited durable state")
	}
	q.PinDays = 0
	q.Annotation = plan.Annotation{Note: "revised"}
	if err := tenant.request(q, 0, "Administrator", now); err != plan.MarkChanged {
		t.Fatal("blind overwrite", err)
	}
	q.PreviousMark = &a
	q.Annotation.Pinned = true
	q.Annotation.Until = a.Until.Add(time.Hour)
	if err := tenant.request(q, 0, "Administrator", now); err != refuse.Invalid {
		t.Fatal("accepted custom deadline")
	}
	q.Annotation.Until = a.Until
	testkit.Must(t, tenant.request(q, 0, "Administrator", now.Add(time.Hour)))
	if n := tenant.state.Notes[point]; !n.Until.Equal(a.Until) || n.Note != "revised" {
		t.Fatal("note edit changed the deadline")
	}
	if err := tenant.request(q, 0, "Administrator", now); err != plan.MarkChanged {
		t.Fatal("stale edit accepted")
	}
}
