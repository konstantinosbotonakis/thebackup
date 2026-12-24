package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOrphanBinding(t *testing.T) {
	a := testHistoryAccount("alice", "202")
	prior := testHistoryAccount("alice", "101")
	a.History = []priorAccount{{ID: prior.ID, Identity: prior.Identity, Repo: prior.Repo, Archived: time.Now(), Hold: recoveryHold{Snapshot: token()}}}
	v := historyView{Name: a.Name, Live: &a.Identity, Domain: a.Domain, Owner: "root"}
	src, err := disconnected(a, State{}, v, prior.ID)
	must(t, err)
	if src.account.ID != prior.ID || src.index != 0 {
		t.Fatal("wrong generation")
	}
	if _, err = disconnected(a, State{}, v, a.ID); err == nil {
		t.Fatal("live identity accepted")
	}
	if _, err = disconnected(a, State{ExpiryHold: true}, v, prior.ID); err == nil {
		t.Fatal("expiry hold ignored")
	}
	v.Owner = "partner"
	moved, err := disconnected(a, State{}, v, prior.ID)
	must(t, err)
	if moved.binding == src.binding {
		t.Fatal("owner change did not invalidate review")
	}
	for _, edit := range []func(*historyView){
		func(h *historyView) { h.Live = nil },
		func(h *historyView) { h.Missing = true },
		func(h *historyView) { h.Busy = true },
		func(h *historyView) { h.Suspended = true },
		func(h *historyView) { h.Changed = true },
		func(h *historyView) { h.Name = "bob" },
	} {
		other := v
		edit(&other)
		if _, err = disconnected(a, State{}, other, prior.ID); err == nil {
			t.Fatal("unsafe disposition")
		}
	}
	absent := historyView{Name: a.Name, Missing: true}
	current, err := disconnected(a, State{}, absent, a.ID)
	must(t, err)
	if current.index != -1 || current.binding == src.binding {
		t.Fatal("wrong missing identity")
	}
	a.Origin = &historyOrigin{UID: prior.UID, Created: prior.Created}
	if _, err = disconnected(a, State{}, v, prior.ID); err == nil {
		t.Fatal("reassigned owner not protected")
	}
	a.Origin = nil
	a.History[0].Created = a.Created
	if _, err = disconnected(a, State{}, v, prior.ID); err == nil {
		t.Fatal("matching creation identity accepted")
	}
	a.Held = &recoveryHold{Snapshot: token()}
	if _, err = disconnected(a, State{}, absent, a.ID); err == nil {
		t.Fatal("active hold accepted")
	}
}

func TestOrphanAgeAndCopyProtection(t *testing.T) {
	now := time.Now().UTC()
	old := Point{ID: token(), Original: token(), Time: now.AddDate(0, 0, -180), Bytes: 755}
	old.Archive = &archiveInfo{Snapshot: token(), Source: old.Original}
	copy := old
	copy.ID = token()
	copy.Archive = &archiveInfo{Snapshot: token(), Source: old.Original}
	newer := Point{ID: token(), Original: token(), Time: old.Time.Add(time.Nanosecond)}
	a := testHistoryAccount("alice", "101")
	a.Copies = []Replica{{Label: "remote", KeyID: token(), Repo: "/private/copy"}}
	plan := func(pin Annotation) orphanPlan {
		return orphanPlan{view: orphanReview{ID: a.ID, Days: 180}, source: orphanSource{account: a, binding: token(), policy: savedPolicy{Notes: map[string]Annotation{old.ID: pin}, Origins: map[string]string{old.ID: old.Original}}},
			stores: []orphanStorePlan{{repo: Repository{Account: a}, points: []Point{newer, old}}, {repo: Repository{Account: Account{Repo: a.Copies[0].Repo}}, points: []Point{copy}}}}
	}
	p := plan(Annotation{})
	must(t, p.prepare(now))
	for i, loc := range p.view.Locations {
		if loc.Due != 1 || len(loc.DuePoints) != 1 || !loc.DuePoints[0].Archive || loc.DuePoints[0].ShortID != p.stores[i].drop[0].ID[:12] || loc.Bytes != 755 || loc.Protected != 0 || len(p.stores[i].drop) != 1 || p.stores[i].drop[0].Original != old.Original {
			t.Fatal(loc)
		}
	}
	data, err := json.Marshal(p.view)
	must(t, err)
	if strings.Contains(string(data), "private") || strings.Contains(string(data), old.ID) || strings.Contains(string(data), copy.ID) {
		t.Fatal("preview exposed private inventory")
	}
	later := now.Add(24 * time.Hour)
	p = plan(Annotation{Pinned: true, Until: later})
	must(t, p.prepare(now))
	if !p.view.Next.Equal(now.Add(time.Nanosecond)) {
		t.Fatal(p.view.Next)
	}
	for _, loc := range p.view.Locations {
		if loc.Protected != 1 || loc.Due != 0 {
			t.Fatal("timed pin lost", loc)
		}
	}
	p = plan(Annotation{Pinned: true, Until: now})
	must(t, p.prepare(now))
	if p.view.Locations[0].Due != 1 {
		t.Fatal("expired pin still active")
	}
	p = plan(Annotation{Pinned: true})
	p.stores[0].points = nil
	must(t, p.prepare(now))
	if !p.view.Next.IsZero() || len(p.stores[1].drop) != 0 {
		t.Fatal("mirror-only pin lost")
	}
	p = plan(Annotation{Pinned: true})
	p.source.policy.Origins = nil
	p.stores[0].points = nil
	if err = p.prepare(now); err != orphanStorage {
		t.Fatal("unmatched pin ignored")
	}
	p = plan(Annotation{})
	p.stores[1].points[0].Time = old.Time.Add(time.Second)
	if err = p.prepare(now); err != orphanStorage {
		t.Fatal("copy time mismatch accepted")
	}
	p = plan(Annotation{})
	p.stores[0].points[1].LockDays = 181
	p.stores[1].points[0].LockDays = 181
	must(t, p.prepare(now))
	if len(p.stores[0].drop)+len(p.stores[1].drop) != 0 {
		t.Fatal("storage protection shortened")
	}
}

func TestOrphanScope(t *testing.T) {
	s := Service{}
	for _, op := range []string{"orphanRules", "previewOrphan", "saveOrphan", "pauseOrphan"} {
		for _, uid := range []uint32{1000, 1001} {
			res, err := s.dispatch(t.Context(), Request{Action: op}, uid)
			if err != denied || res.Orphan != nil || len(res.OrphanRules) != 0 {
				t.Fatal("private operation", op)
			}
		}
	}
	if _, err := s.dispatch(t.Context(), Request{Action: "saveOrphan", Account: "alice", HistoryID: "../bob"}, 0); err != invalid {
		t.Fatal("bad target")
	}
	s.orphans.unavailable = true
	if _, err := s.dispatch(t.Context(), Request{Action: "orphanRules"}, 0); err != orphanUnavailable {
		t.Fatal(err)
	}
}

func TestOrphanClaim(t *testing.T) {
	var b orphanStore
	path := filepath.Join(t.TempDir(), "retention")
	must(t, b.open(path))
	r := orphanRule{orphanStatus: orphanStatus{Account: "alice", ID: token(), Days: 1, Next: time.Now().UTC(), State: "Scheduled"}, Binding: token(), Inventory: token()}
	must(t, b.commit(&r))
	stale := r
	if private(path, false) != nil {
		t.Skip("requires root-owned journal in Linux lab")
	}
	r.State = "Running"
	r.Next = time.Time{}
	must(t, b.commit(&r))
	if !b.running(&r) {
		t.Fatal("missing reservation")
	}
	if err := b.commit(&stale); err != orphanChanged {
		t.Fatal("stale policy replaced worker")
	}
	var restarted orphanStore
	must(t, restarted.open(path))
	rows, err := restarted.snapshot()
	must(t, err)
	if rows[r.ID].State != "Interrupted" || !rows[r.ID].Next.IsZero() || b.running(&r) {
		t.Fatal("interrupted work resumed")
	}
	if err = b.commit(&r); err != orphanUnavailable {
		t.Fatal("stale daemon overwrote changed file")
	}
}
