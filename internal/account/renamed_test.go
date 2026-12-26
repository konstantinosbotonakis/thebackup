package account

import (
	"slices"
	"testing"
	"time"

	"thebackup/internal/system"
)

func TestFormerNames(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 12, d, 12, 0, 0, 0, time.UTC) }
	hold := RecoveryHold{Snapshot: system.Token()}
	a := Account{Identity: Identity{Name: "alice", UID: 1001, GID: 1001, Home: "/home/alice", Created: "100"}, ID: system.Token(), Repo: "/backup/alice",
		History: []PriorAccount{{Identity: Identity{Name: "alice", UID: 900, GID: 900, Home: "/home/alice", Created: "50"}, ID: system.Token(), Repo: "/backup/alice-old", Hold: hold, Archived: day(1)}}}
	if !a.ValidHistory() {
		t.Fatal("the test needs a valid account")
	}
	live := a.Identity
	live.Name, live.Home = "alicia", "/home/alicia"
	b := a.Renamed(live, "new.example.test", day(10))
	live.Name, live.Home = "alix", "/home/alix"
	c := b.Renamed(live, "new.example.test", day(20))
	if c.ID != a.ID || c.Repo != a.Repo || c.Identity != live || c.EnvFile() != a.ID+".env" || c.Domain != "new.example.test" || !c.ValidHistory() || !validNames(c.Former) {
		t.Fatal(c)
	}
	for d, want := range map[int]string{5: "alice", 10: "alicia", 15: "alicia", 20: "alix", 25: "alix"} {
		if got := c.NameAt(day(d)); got != want {
			t.Errorf("day %d: %s", d, got)
		}
	}
	if !slices.Equal(c.Names(), []string{"alix", "alice", "alicia"}) || !c.Knows("alice") || c.Knows("bob") {
		t.Fatal(c.Names())
	}
	if earlier := c.Generations()[1]; earlier.Name != "alix" || earlier.NameAt(day(2)) != "alice" {
		t.Fatal("the history of the earlier account", earlier)
	}
	if a.Name != "alice" || a.Former != nil || a.History[0].Name != "alice" || len(b.Former) != 1 {
		t.Fatal("changed the account it started from")
	}
	if validNames([]FormerName{{Name: "../x", Until: day(1)}}) || validNames([]FormerName{{Name: "alice"}}) {
		t.Fatal("damaged names accepted")
	}
}

func TestPresentDatabaseNames(t *testing.T) {
	a := Account{Identity: Identity{Name: "cedarwood"}, Former: []FormerName{{Name: "cedarstore"}, {Name: "shop"}}}
	live := func(names ...string) func(string) bool {
		return func(name string) bool { return slices.Contains(names, name) }
	}
	for _, c := range []struct {
		saved, want string
		live        func(string) bool
	}{
		{"cedarstore_web", "cedarwood_web", live("cedarwood_web")},
		{"shop_web", "cedarwood_web", live("cedarwood_web")},
		{"cedarsto_web", "cedarwoo_web", live("cedarwoo_web")},
		{"cedarstore_web", "cedarstore_web", live("cedarstore_web", "cedarwood_web")},
		{"cedarstore_web", "cedarstore_web", live()},
		{"other_web", "other_web", live("cedarwood_web")},
	} {
		if got := a.Present(c.saved, c.live); got != c.want {
			t.Errorf("%s: %s", c.saved, got)
		}
	}
}
