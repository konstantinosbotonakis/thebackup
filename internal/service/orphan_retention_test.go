package service

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/history"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestOrphanBinding(t *testing.T) {
	a := testHistoryAccount("alice", "202")
	prior := testHistoryAccount("alice", "101")
	a.History = []account.PriorAccount{{ID: prior.ID, Identity: prior.Identity, Repo: prior.Repo, Archived: time.Now(), Hold: account.RecoveryHold{Snapshot: system.Token()}}}
	v := history.View{Name: a.Name, Live: &a.Identity, Domain: a.Domain, Owner: "root"}
	src, err := disconnected(a, job.State{}, v, prior.ID)
	testkit.Must(t, err)
	if src.account.ID != prior.ID || src.index != 0 {
		t.Fatal("wrong generation")
	}
	if _, err = disconnected(a, job.State{}, v, a.ID); err == nil {
		t.Fatal("live identity accepted")
	}
	if _, err = disconnected(a, job.State{ExpiryHold: true}, v, prior.ID); err == nil {
		t.Fatal("expiry hold ignored")
	}
	v.Owner = "partner"
	moved, err := disconnected(a, job.State{}, v, prior.ID)
	testkit.Must(t, err)
	if moved.binding == src.binding {
		t.Fatal("owner change did not invalidate review")
	}
	for _, edit := range []func(*history.View){
		func(h *history.View) { h.Live = nil },
		func(h *history.View) { h.Missing = true },
		func(h *history.View) { h.Busy = true },
		func(h *history.View) { h.Suspended = true },
		func(h *history.View) { h.Changed = true },
		func(h *history.View) { h.Name = "bob" },
	} {
		other := v
		edit(&other)
		if _, err = disconnected(a, job.State{}, other, prior.ID); err == nil {
			t.Fatal("unsafe disposition")
		}
	}
	absent := history.View{Name: a.Name, Missing: true}
	current, err := disconnected(a, job.State{}, absent, a.ID)
	testkit.Must(t, err)
	if current.index != -1 || current.binding == src.binding {
		t.Fatal("wrong missing identity")
	}
	a.Origin = &account.HistoryOrigin{UID: prior.UID, Created: prior.Created}
	if _, err = disconnected(a, job.State{}, v, prior.ID); err == nil {
		t.Fatal("reassigned owner not protected")
	}
	a.Origin = nil
	a.History[0].Created = a.Created
	if _, err = disconnected(a, job.State{}, v, prior.ID); err == nil {
		t.Fatal("matching creation identity accepted")
	}
	a.Held = &account.RecoveryHold{Snapshot: system.Token()}
	if _, err = disconnected(a, job.State{}, absent, a.ID); err == nil {
		t.Fatal("active hold accepted")
	}
}

func TestOrphanAgeAndCopyProtection(t *testing.T) {
	now := time.Now().UTC()
	old := storage.Point{ID: system.Token(), Original: system.Token(), Time: now.AddDate(0, 0, -180), Bytes: 755}
	old.Archive = &storage.ArchiveInfo{Snapshot: system.Token(), Source: old.Original}
	copy := old
	copy.ID = system.Token()
	copy.Archive = &storage.ArchiveInfo{Snapshot: system.Token(), Source: old.Original}
	newer := storage.Point{ID: system.Token(), Original: system.Token(), Time: old.Time.Add(time.Nanosecond)}
	a := testHistoryAccount("alice", "101")
	a.Copies = []account.Replica{{Label: "remote", KeyID: system.Token(), Repo: "/private/copy"}}
	item := func(pin plan.Annotation) orphanPlan {
		return orphanPlan{view: orphanReview{ID: a.ID, Days: 180}, source: orphanSource{account: a, binding: system.Token(), policy: account.SavedPolicy{Notes: map[string]plan.Annotation{old.ID: pin}, Origins: map[string]string{old.ID: old.Original}}},
			stores: []orphanStorePlan{{repo: storage.Repository{Account: a}, points: []storage.Point{newer, old}}, {repo: storage.Repository{Account: account.Account{Repo: a.Copies[0].Repo}}, points: []storage.Point{copy}}}}
	}
	p := item(plan.Annotation{})
	testkit.Must(t, p.prepare(now))
	for i, loc := range p.view.Locations {
		if loc.Due != 1 || len(loc.DuePoints) != 1 || !loc.DuePoints[0].Archive || loc.DuePoints[0].ShortID != p.stores[i].drop[0].ID[:12] || loc.Bytes != 755 || loc.Protected != 0 || len(p.stores[i].drop) != 1 || p.stores[i].drop[0].Original != old.Original {
			t.Fatal(loc)
		}
	}
	data, err := json.Marshal(p.view)
	testkit.Must(t, err)
	if strings.Contains(string(data), "private") || strings.Contains(string(data), old.ID) || strings.Contains(string(data), copy.ID) {
		t.Fatal("preview exposed private inventory")
	}
	later := now.Add(24 * time.Hour)
	p = item(plan.Annotation{Pinned: true, Until: later})
	testkit.Must(t, p.prepare(now))
	if !p.view.Next.Equal(now.Add(time.Nanosecond)) {
		t.Fatal(p.view.Next)
	}
	for _, loc := range p.view.Locations {
		if loc.Protected != 1 || loc.Due != 0 {
			t.Fatal("timed pin lost", loc)
		}
	}
	p = item(plan.Annotation{Pinned: true, Until: now})
	testkit.Must(t, p.prepare(now))
	if p.view.Locations[0].Due != 1 {
		t.Fatal("expired pin still active")
	}
	p = item(plan.Annotation{Pinned: true})
	p.stores[0].points = nil
	testkit.Must(t, p.prepare(now))
	if !p.view.Next.IsZero() || len(p.stores[1].drop) != 0 {
		t.Fatal("mirror-only pin lost")
	}
	p = item(plan.Annotation{Pinned: true})
	p.source.policy.Origins = nil
	p.stores[0].points = nil
	if err = p.prepare(now); err != orphanStorage {
		t.Fatal("unmatched pin ignored")
	}
	p = item(plan.Annotation{})
	p.stores[1].points[0].Time = old.Time.Add(time.Second)
	if err = p.prepare(now); err != orphanStorage {
		t.Fatal("copy time mismatch accepted")
	}
	p = item(plan.Annotation{})
	p.stores[0].points[1].LockDays = 181
	p.stores[1].points[0].LockDays = 181
	testkit.Must(t, p.prepare(now))
	if len(p.stores[0].drop)+len(p.stores[1].drop) != 0 {
		t.Fatal("storage protection shortened")
	}
}

func TestOrphanScope(t *testing.T) {
	s := Service{}
	for _, op := range []string{"orphanRules", "previewOrphan", "saveOrphan", "pauseOrphan"} {
		for _, uid := range []uint32{1000, 1001} {
			res, err := s.dispatch(t.Context(), Request{Action: op}, uid)
			if err != refuse.Denied || res.Orphan != nil || len(res.OrphanRules) != 0 {
				t.Fatal("private operation", op)
			}
		}
	}
	if _, err := s.dispatch(t.Context(), Request{Action: "saveOrphan", Account: "alice", HistoryID: "../bob"}, 0); err != refuse.Invalid {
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
	testkit.Must(t, b.open(path))
	r := orphanRule{OrphanStatus: history.OrphanStatus{Account: "alice", ID: system.Token(), Days: 1, Next: time.Now().UTC(), State: "Scheduled"}, Binding: system.Token(), Inventory: system.Token()}
	testkit.Must(t, b.commit(&r))
	stale := r
	if system.Private(path, false) != nil {
		t.Skip("requires root-owned journal in Linux lab")
	}
	r.State = "Running"
	r.Next = time.Time{}
	testkit.Must(t, b.commit(&r))
	if !b.running(&r) {
		t.Fatal("missing reservation")
	}
	if err := b.commit(&stale); err != orphanChanged {
		t.Fatal("stale policy replaced worker")
	}
	var restarted orphanStore
	testkit.Must(t, restarted.open(path))
	rows, err := restarted.snapshot()
	testkit.Must(t, err)
	if rows[r.ID].State != "Interrupted" || !rows[r.ID].Next.IsZero() || b.running(&r) {
		t.Fatal("interrupted work resumed")
	}
	if err = b.commit(&r); err != orphanUnavailable {
		t.Fatal("stale daemon overwrote changed file")
	}
}
