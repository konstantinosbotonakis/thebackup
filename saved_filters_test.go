package main

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func librarySample() savedFilter {
	return savedFilter{ID: token(), Version: token(), Name: "Partner shops", Filter: sampleGroup().Filter}
}
func linkedSample(f savedFilter) GroupFilter {
	return GroupFilter{Status: "any", Rows: [][]AccountRule{{{Field: "saved", Values: []string{f.ID}, Version: f.Version}}}}
}

func TestLibraryRule(t *testing.T) {
	f := librarySample()
	must(t, f.Filter.prepare())
	g := linkedSample(f)
	must(t, g.bind([]savedFilter{f}))
	m := groupMember{Name: "alice", accountDetails: accountDetails{Owner: "partner", Package: "shop"}}
	noQuota := func() accountUsage { t.Fatal("unneeded quota"); return accountUsage{} }
	if ok, err := g.matches(m, noQuota); !ok || err != nil {
		t.Fatal("saved rules failed")
	}
	g.Rows[0][0].Exclude = true
	if ok, err := g.matches(m, noQuota); ok || err != nil {
		t.Fatal("negation failed")
	}
	m.Package = ""
	if ok, err := g.matches(m, noQuota); ok || err != missingAttribute {
		t.Fatal("unknown value satisfied exclusion")
	}
	m.Suspended = true
	if ok, err := g.matches(m, noQuota); !ok || err != nil {
		t.Fatal("saved status ignored")
	}
	if g.bind(nil) == nil {
		t.Fatal("dangling link")
	}
	bad := linkedSample(f)
	bad.Rows[0][0].Version = token()
	if !errors.Is(bad.bind([]savedFilter{f}), filterChanged) {
		t.Fatal("stale link accepted")
	}
	if linked := linkedSample(f); linked.prepare() == nil {
		t.Fatal("nested saved filter")
	}
}

func TestFilterBookCompatibility(t *testing.T) {
	jobs, err := changeGroup(nil, sampleGroup(), false)
	must(t, err)
	b, err := json.Marshal(jobs)
	must(t, err)
	legacy, err := parseGroupBook(b)
	must(t, err)
	if len(legacy.Jobs) != 1 || len(legacy.Filters) != 0 {
		t.Fatal("legacy job lost")
	}
	f := librarySample()
	jobs[0].Filter = linkedSample(f)
	book := groupBook{Schema: 1, Filters: []savedFilter{f}, Jobs: jobs}
	b, err = json.Marshal(book)
	must(t, err)
	saved, err := parseGroupBook(b)
	must(t, err)
	if saved.Jobs[0].Filter.Rows[0][0].linked == nil {
		t.Fatal("lost reference")
	}
	for _, bad := range []groupBook{
		{Schema: 1, Jobs: jobs}, {Schema: 2, Filters: book.Filters, Jobs: jobs},
		{Schema: 1, Jobs: jobs, Filters: []savedFilter{f, f}},
		{Schema: 1, Jobs: jobs, Filters: []savedFilter{{ID: f.ID, Version: f.Version, Name: "x", Filter: linkedSample(f)}}},
	} {
		raw, e := json.Marshal(bad)
		must(t, e)
		if _, e = parseGroupBook(raw); e == nil {
			t.Fatal("invalid group configuration accepted")
		}
	}
	for _, raw := range []string{"null", "{}", "[]{}"} {
		if _, e := parseGroupBook([]byte(raw)); e == nil {
			t.Fatal(raw)
		}
	}
}

func TestLibraryUsage(t *testing.T) {
	f := librarySample()
	g := linkedSample(f)
	g.Rows = append(g.Rows, g.Rows[0])
	b := groupBook{Filters: []savedFilter{f}}
	for _, name := range []string{"Weekly", "Daily"} {
		b.Jobs = append(b.Jobs, GroupJob{Plan: BackupPlan{Name: name}, Filter: g})
	}
	used := b.entries()[0].UsedBy
	if len(used) != 2 || used[0] != "Daily" || used[1] != "Weekly" {
		t.Fatalf("unexpected usage: %v", used)
	}
}

func TestDuplicateLinkedGroup(t *testing.T) {
	f := librarySample()
	must(t, f.prepare())
	g := sampleGroup()
	g.Filter = linkedSample(f)
	jobs, err := changeGroup(nil, g, false, f)
	must(t, err)
	jobs[0].Plan.Times[0].Last = "yesterday"
	jobs[0].Report = &GroupReport{Queued: 1}
	copy := jobs[0]
	copy.Plan.Name, copy.Plan.ID, copy.Plan.Disabled = "Pilot copy", "", true
	copy.Version = ""
	updated, err := changeGroup(jobs, copy, false, f)
	must(t, err)
	a, b := updated[0], updated[1]
	if a.Plan.ID == b.Plan.ID || a.Version == b.Version || !b.Plan.Disabled || b.Report != nil || b.Plan.Times[0].Last != "" || !b.Filter.uses(f.ID) {
		t.Fatal("duplicate inherited history or lost its saved filter")
	}
	if a.Plan.Disabled || a.Report == nil || a.Plan.Times[0].Last != "yesterday" {
		t.Fatal("original job changed")
	}
}

func TestFilterEdits(t *testing.T) {
	f := librarySample()
	must(t, f.Filter.prepare())
	job := sampleGroup()
	job.Plan.ID, job.Version = token(), token()
	job.Plan.Times[0].Last = "yesterday"
	job.Report = &GroupReport{Matched: 3}
	job.Filter = linkedSample(f)
	must(t, job.Filter.bind([]savedFilter{f}))
	before := groupBook{Schema: 1, Jobs: []GroupJob{job}, Filters: []savedFilter{f}}
	old := reviewDigest(before)
	if _, err := before.editFilter(f, true, time.Now()); err != filterInUse {
		t.Fatal("removed linked filter", err)
	}
	rename := f
	rename.Name = "Shop owners"
	renamed, err := before.editFilter(rename, false, time.Now())
	must(t, err)
	if renamed.Jobs[0].Version != job.Version || renamed.Jobs[0].Report == nil {
		t.Fatal("rename invalidated work")
	}
	change := f
	change.Filter = GroupFilter{Status: "suspended", All: true}
	after, err := before.editFilter(change, false, time.Now())
	must(t, err)
	if after.Jobs[0].Version == job.Version || after.Jobs[0].Report != nil || after.Jobs[0].Plan.Times[0].Last != "yesterday" {
		t.Fatal("stale report, receipt or schedule replay")
	}
	if after.Jobs[0].Filter.Rows[0][0].Version != after.Filters[0].Version || after.Filters[0].Version == f.Version {
		t.Fatal("job reference not advanced")
	}
	if reviewDigest(before) != old || before.Jobs[0].Filter.Rows[0][0].linked.Status != "active" {
		t.Fatal("mutated published state")
	}
	if _, err = after.editFilter(change, false, time.Now()); err != filterChanged {
		t.Fatal("stale edit")
	}
	duplicate := f
	duplicate.ID = ""
	duplicate.Version = ""
	duplicate.Name = " partner SHOPS "
	if _, err = before.editFilter(duplicate, false, time.Now()); err != filterNameTaken {
		t.Fatal("duplicate name accepted")
	}
	unlinked := after
	unlinked.Jobs = nil
	cleaned, err := unlinked.editFilter(after.Filters[0], true, time.Now())
	must(t, err)
	if len(cleaned.Filters) > 0 || len(cleaned.Jobs) != 0 {
		t.Fatal("removal")
	}
}
