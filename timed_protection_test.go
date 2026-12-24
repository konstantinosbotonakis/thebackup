package main

import (
	"testing"
	"time"
)

func TestTimedProtection(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 30, 0, 0, time.FixedZone("local", 7200))
	point := token()
	tenant := &Tenant{repo: Repository{Work: t.TempDir()}, state: State{Points: []Point{{ID: point}}}}
	q := Request{Action: "annotate", ID: point, PinDays: 2, Annotation: Annotation{Pinned: true, Note: "keep this"}}
	if err := tenant.request(q, 123, "Account", now); err != denied {
		t.Fatal("customer changed a protection")
	}
	must(t, tenant.request(q, 0, "Administrator", now))
	a := tenant.state.Notes[point]
	if !a.Until.Equal(now.Add(48*time.Hour)) || a.Until.Location() != time.UTC {
		t.Fatal(a)
	}
	if !tenant.state.retentionNotes(a.Until.Add(-1))[point].Pinned {
		t.Fatal("protection released early")
	}
	if got := tenant.state.retentionNotes(a.Until)[point]; got.Pinned || !got.Until.IsZero() || got.Note != "keep this" {
		t.Fatal(got)
	}
	if !tenant.state.Notes[point].Pinned {
		t.Fatal("preview edited durable state")
	}
	q.PinDays = 0
	q.Annotation = Annotation{Note: "revised"}
	if err := tenant.request(q, 0, "Administrator", now); err != markChanged {
		t.Fatal("blind overwrite", err)
	}
	q.PreviousMark = &a
	q.Annotation.Pinned = true
	q.Annotation.Until = a.Until.Add(time.Hour)
	if err := tenant.request(q, 0, "Administrator", now); err != invalid {
		t.Fatal("accepted custom deadline")
	}
	q.Annotation.Until = a.Until
	must(t, tenant.request(q, 0, "Administrator", now.Add(time.Hour)))
	if n := tenant.state.Notes[point]; !n.Until.Equal(a.Until) || n.Note != "revised" {
		t.Fatal("note edit changed the deadline")
	}
	if err := tenant.request(q, 0, "Administrator", now); err != markChanged {
		t.Fatal("stale edit accepted")
	}
}

func TestTimedProtectionVault(t *testing.T) {
	now := time.Now().UTC()
	first, second, original, target := token(), token(), token(), token()
	until := now.Add(24 * time.Hour)
	p := savedPolicy{Notes: map[string]Annotation{first: {Pinned: true, Until: until}, second: {Pinned: true, Until: until.Add(time.Hour)}}, Origins: map[string]string{first: original, second: original}}
	must(t, p.validate(Account{}))
	pts := []Point{{ID: target, Original: original}}
	resumed := p.resume(now, pts, token())
	if !resumed.Notes[target].Until.Equal(until.Add(time.Hour)) {
		t.Fatal("longer window lost")
	}
	p.Notes[second] = Annotation{Pinned: true}
	if got := p.remapNotes(pts)[target]; !got.Pinned || !got.Until.IsZero() {
		t.Fatal("permanent protection shortened")
	}
	p.Notes[first] = Annotation{Until: until}
	if p.validate(Account{}) == nil {
		t.Fatal("orphaned deadline accepted")
	}
	for _, q := range []Request{{PinDays: 1}, {PinDays: -1, Annotation: Annotation{Pinned: true}}, {PinDays: 36501, Annotation: Annotation{Pinned: true}}} {
		if _, err := (Annotation{}).update(q, now); err == nil {
			t.Fatal("invalid duration")
		}
	}
}
