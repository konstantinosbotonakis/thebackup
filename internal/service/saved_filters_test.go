package service

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/plan"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func librarySample() groups.SavedFilter {
	return groups.SavedFilter{ID: system.Token(), Version: system.Token(), Name: "Partner shops", Filter: sampleGroup().Filter}
}
func linkedSample(f groups.SavedFilter) groups.GroupFilter {
	return groups.GroupFilter{Status: "any", Rows: [][]groups.AccountRule{{{Field: "saved", Values: []string{f.ID}, Version: f.Version}}}}
}

func TestLibraryRule(t *testing.T) {
	f := librarySample()
	testkit.Must(t, f.Filter.Prepare())
	g := linkedSample(f)
	testkit.Must(t, g.Bind([]groups.SavedFilter{f}))
	m := groups.Member{Name: "alice", Details: account.Details{Owner: "partner", Package: "shop"}}
	noQuota := func() groups.AccountUsage { t.Fatal("unneeded quota"); return groups.AccountUsage{} }
	if ok, err := g.Matches(m, noQuota); !ok || err != nil {
		t.Fatal("saved rules failed")
	}
	g.Rows[0][0].Exclude = true
	if ok, err := g.Matches(m, noQuota); ok || err != nil {
		t.Fatal("negation failed")
	}
	m.Package = ""
	if ok, err := g.Matches(m, noQuota); ok || err != groups.MissingAttribute {
		t.Fatal("unknown value satisfied exclusion")
	}
	m.Suspended = true
	if ok, err := g.Matches(m, noQuota); !ok || err != nil {
		t.Fatal("saved status ignored")
	}
	if g.Bind(nil) == nil {
		t.Fatal("dangling link")
	}
	bad := linkedSample(f)
	bad.Rows[0][0].Version = system.Token()
	if !errors.Is(bad.Bind([]groups.SavedFilter{f}), groups.FilterChanged) {
		t.Fatal("stale link accepted")
	}
	if linked := linkedSample(f); linked.Prepare() == nil {
		t.Fatal("nested saved filter")
	}
}

func TestFilterBookCompatibility(t *testing.T) {
	jobs, err := groups.ChangeGroup(nil, sampleGroup(), false)
	testkit.Must(t, err)
	b, err := json.Marshal(jobs)
	testkit.Must(t, err)
	legacy, err := groups.ParseGroupBook(b)
	testkit.Must(t, err)
	if len(legacy.Jobs) != 1 || len(legacy.Filters) != 0 {
		t.Fatal("legacy job lost")
	}
	f := librarySample()
	jobs[0].Filter = linkedSample(f)
	book := groups.Book{Schema: 1, Filters: []groups.SavedFilter{f}, Jobs: jobs}
	b, err = json.Marshal(book)
	testkit.Must(t, err)
	saved, err := groups.ParseGroupBook(b)
	testkit.Must(t, err)
	if saved.Jobs[0].Filter.Rows[0][0].Linked == nil {
		t.Fatal("lost reference")
	}
	for _, bad := range []groups.Book{
		{Schema: 1, Jobs: jobs}, {Schema: 2, Filters: book.Filters, Jobs: jobs},
		{Schema: 1, Jobs: jobs, Filters: []groups.SavedFilter{f, f}},
		{Schema: 1, Jobs: jobs, Filters: []groups.SavedFilter{{ID: f.ID, Version: f.Version, Name: "x", Filter: linkedSample(f)}}},
	} {
		raw, e := json.Marshal(bad)
		testkit.Must(t, e)
		if _, e = groups.ParseGroupBook(raw); e == nil {
			t.Fatal("invalid group configuration accepted")
		}
	}
	for _, raw := range []string{"null", "{}", "[]{}"} {
		if _, e := groups.ParseGroupBook([]byte(raw)); e == nil {
			t.Fatal(raw)
		}
	}
}

func TestLibraryUsage(t *testing.T) {
	f := librarySample()
	g := linkedSample(f)
	g.Rows = append(g.Rows, g.Rows[0])
	b := groups.Book{Filters: []groups.SavedFilter{f}}
	for _, name := range []string{"Weekly", "Daily"} {
		b.Jobs = append(b.Jobs, groups.GroupJob{Plan: plan.BackupPlan{Name: name}, Filter: g})
	}
	used := b.Entries()[0].UsedBy
	if len(used) != 2 || used[0] != "Daily" || used[1] != "Weekly" {
		t.Fatalf("unexpected usage: %v", used)
	}
}

func TestDuplicateLinkedGroup(t *testing.T) {
	f := librarySample()
	testkit.Must(t, f.Prepare())
	g := sampleGroup()
	g.Filter = linkedSample(f)
	jobs, err := groups.ChangeGroup(nil, g, false, f)
	testkit.Must(t, err)
	jobs[0].Plan.Times[0].Last = "yesterday"
	jobs[0].Report = &groups.GroupReport{Queued: 1}
	copy := jobs[0]
	copy.Plan.Name, copy.Plan.ID, copy.Plan.Disabled = "Pilot copy", "", true
	copy.Version = ""
	updated, err := groups.ChangeGroup(jobs, copy, false, f)
	testkit.Must(t, err)
	a, b := updated[0], updated[1]
	if a.Plan.ID == b.Plan.ID || a.Version == b.Version || !b.Plan.Disabled || b.Report != nil || b.Plan.Times[0].Last != "" || !b.Filter.Uses(f.ID) {
		t.Fatal("duplicate inherited history or lost its saved filter")
	}
	if a.Plan.Disabled || a.Report == nil || a.Plan.Times[0].Last != "yesterday" {
		t.Fatal("original job changed")
	}
}

func TestFilterEdits(t *testing.T) {
	f := librarySample()
	testkit.Must(t, f.Filter.Prepare())
	job := sampleGroup()
	job.Plan.ID, job.Version = system.Token(), system.Token()
	job.Plan.Times[0].Last = "yesterday"
	job.Report = &groups.GroupReport{Matched: 3}
	job.Filter = linkedSample(f)
	testkit.Must(t, job.Filter.Bind([]groups.SavedFilter{f}))
	before := groups.Book{Schema: 1, Jobs: []groups.GroupJob{job}, Filters: []groups.SavedFilter{f}}
	old := system.ReviewDigest(before)
	if _, err := before.EditFilter(f, true, time.Now()); err != groups.FilterInUse {
		t.Fatal("removed linked filter", err)
	}
	rename := f
	rename.Name = "Shop owners"
	renamed, err := before.EditFilter(rename, false, time.Now())
	testkit.Must(t, err)
	if renamed.Jobs[0].Version != job.Version || renamed.Jobs[0].Report == nil {
		t.Fatal("rename invalidated work")
	}
	change := f
	change.Filter = groups.GroupFilter{Status: "suspended", All: true}
	after, err := before.EditFilter(change, false, time.Now())
	testkit.Must(t, err)
	if after.Jobs[0].Version == job.Version || after.Jobs[0].Report != nil || after.Jobs[0].Plan.Times[0].Last != "yesterday" {
		t.Fatal("stale report, receipt or schedule replay")
	}
	if after.Jobs[0].Filter.Rows[0][0].Version != after.Filters[0].Version || after.Filters[0].Version == f.Version {
		t.Fatal("job reference not advanced")
	}
	if system.ReviewDigest(before) != old || before.Jobs[0].Filter.Rows[0][0].Linked.Status != "active" {
		t.Fatal("mutated published state")
	}
	if _, err = after.EditFilter(change, false, time.Now()); err != groups.FilterChanged {
		t.Fatal("stale edit")
	}
	duplicate := f
	duplicate.ID = ""
	duplicate.Version = ""
	duplicate.Name = " partner SHOPS "
	if _, err = before.EditFilter(duplicate, false, time.Now()); err != groups.FilterNameTaken {
		t.Fatal("duplicate name accepted")
	}
	unlinked := after
	unlinked.Jobs = nil
	cleaned, err := unlinked.EditFilter(after.Filters[0], true, time.Now())
	testkit.Must(t, err)
	if len(cleaned.Filters) > 0 || len(cleaned.Jobs) != 0 {
		t.Fatal("removal")
	}
}
