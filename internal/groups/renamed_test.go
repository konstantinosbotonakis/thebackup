package groups

import (
	"slices"
	"testing"

	"thebackup/internal/system"
)

func TestSharedJobsFollowANewName(t *testing.T) {
	id := system.Token()
	names := func(values ...string) GroupFilter {
		return GroupFilter{Status: "active", Rows: [][]AccountRule{{{Field: "account", Values: values}}}}
	}
	b := Book{Filters: []SavedFilter{{ID: system.Token(), Version: system.Token(), Name: "Shops", Filter: names("alice")}}, Jobs: []GroupJob{
		{Filter: names("alice", "bob"), Report: &GroupReport{Members: []MonitoredMember{{Account: "alice", Binding: id}, {Account: "bob", Binding: system.Token()}}}},
		{Filter: GroupFilter{Status: "any", Rows: [][]AccountRule{{{Field: "owner", Values: []string{"alice"}}}, {{Field: "domain", Values: []string{"alice"}}}}}},
	}}
	next, changed := b.Renamed(id, "alice", "alicia")
	if !changed || next.Filters[0].Version != b.Filters[0].Version {
		t.Fatal("not changed")
	}
	if got := next.Filters[0].Filter.Rows[0][0].Values; !slices.Equal(got, []string{"alicia"}) {
		t.Error("saved filter", got)
	}
	if got := next.Jobs[0].Filter.Rows[0][0].Values; !slices.Equal(got, []string{"bob", "alicia"}) {
		t.Error("job", got)
	}
	if next.Jobs[0].Report.Members[0].Account != "alicia" || next.Jobs[0].Report.Members[1].Account != "bob" {
		t.Error("report", next.Jobs[0].Report.Members)
	}
	if next.Jobs[1].Filter.Rows[0][0].Values[0] != "alicia" || next.Jobs[1].Filter.Rows[1][0].Values[0] != "alice" {
		t.Error("only accounts and owners have the name", next.Jobs[1].Filter.Rows)
	}
	if b.Jobs[0].Filter.Rows[0][0].Values[0] != "alice" || b.Jobs[0].Report.Members[0].Account != "alice" || b.Filters[0].Filter.Rows[0][0].Values[0] != "alice" {
		t.Error("changed the book that others read")
	}
	if _, changed = next.Renamed(id, "alice", "alicia"); changed {
		t.Error("a second time changes nothing")
	}
}
