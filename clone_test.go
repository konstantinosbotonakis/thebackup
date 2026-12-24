package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCloneTransfer(t *testing.T) {
	data := bytes.Repeat([]byte{7}, (cloneBatch+1)*cloneBlock+512)
	f, err := os.CreateTemp(t.TempDir(), "incoming")
	must(t, err)
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sync := func(sent int64) {
		t.Helper()
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		end, _ := ctx.Deadline()
		must(t, a.SetDeadline(end))
		must(t, b.SetDeadline(end))
		stats := cloneStats{Bytes: int64(len(data))}
		m := cloneManifest{stats.Bytes, cloneHash(data)}
		done := make(chan error, 1)
		go func() { done <- (cloneWire{a, a}).receiveBlocks(ctx, f, m); a.Close() }()
		must(t, (cloneWire{b, b}).sendBlocks(ctx, bytes.NewReader(data), &stats))
		must(t, <-done)
		if stats.Sent != sent {
			t.Fatalf("sent %d bytes, want %d", stats.Sent, sent)
		}
		check, err := os.ReadFile(f.Name())
		must(t, err)
		if !bytes.Equal(check, data) {
			t.Fatal("data mismatch")
		}
	}
	sync(int64(len(data)))
	sync(0)
	data[cloneBlock+1]++
	sync(cloneBlock)
	must(t, f.Truncate(3*cloneBlock+14))
	sync(int64(len(data) - 3*cloneBlock))
	data = data[:cloneBlock]
	sync(0)
}

func TestCloneCorruptStream(t *testing.T) {
	var buf bytes.Buffer
	dst, err := os.CreateTemp(t.TempDir(), "partial")
	must(t, err)
	defer dst.Close()
	block := make([]byte, 1024)
	m := cloneManifest{1024, cloneHash(block)}
	w := cloneWire{&buf, &buf}
	must(t, w.send([]string{m.Digest}))
	block[0] = 1
	buf.Write(block)
	if err = (cloneWire{&buf, io.Discard}).receiveBlocks(t.Context(), dst, m); !errors.Is(err, invalid) {
		t.Fatal("bad block accepted", err)
	}
	for _, raw := range [][]byte{{0xff, 0xff, 0xff, 0xff}, {0, 0, 0, 0}, {0, 0, 0, 8, '{'}} {
		var q cloneRequest
		if (cloneWire{bytes.NewReader(raw), io.Discard}).read(&q) == nil {
			t.Fatal("bad frame")
		}
	}
}

func TestClonePackage(t *testing.T) {
	src := t.TempDir()
	put := func(p, s string) {
		f := filepath.Join(src, p)
		must(t, os.MkdirAll(filepath.Dir(f), 0700))
		must(t, os.WriteFile(f, []byte(s), 0600))
	}
	put("cp/alice", "USER=alice\nDNS=alice.example.test\n")
	put("homedir/logs/cache.txt", "omit")
	put("homedir/blog/private.log", "omit")
	put("homedir/public_html/site/.cache/secret", "omit")
	put("homedir/.cache/other", "omit")
	put("homedir/mail/a/cur/message", "omit")
	put("homedir/etc/domain/passwd", "structure")
	put("cron/alice", "omit")
	put("mysql/alice_shop.sql", "omit")
	put("homedir/live.txt", "keep")
	for n, target := range map[string]string{"linked": "live.txt", "abs": "/etc/passwd", "escape": "../../other"} {
		must(t, os.Symlink(target, filepath.Join(src, "homedir", n)))
	}
	q := cloneRequest{Account: "alice", Domain: "alice.example.test"}
	f, err := os.CreateTemp(t.TempDir(), "stage")
	must(t, err)
	defer f.Close()
	var stats cloneStats
	var buf bytes.Buffer
	must(t, writeCloneTar(t.Context(), src, "cpmove-alice", cloneSpec{Skip: []string{"mail", "mysql", "cron"}}, []string{"logs", "*.log", "**/.cache"}, &buf, &stats))
	if stats.Skipped != 2 {
		t.Fatal("unsafe link accounting")
	}
	_, err = f.Write(buf.Bytes())
	must(t, err)
	m := cloneManifest{int64(buf.Len()), cloneHash(buf.Bytes())}
	must(t, verifyClonePackage(t.Context(), f, q, m))
	if bytes.Contains(buf.Bytes(), []byte("omit")) || !bytes.Contains(buf.Bytes(), []byte("structure")) || !bytes.Contains(buf.Bytes(), []byte("linked")) {
		t.Fatal("wrong selection")
	}
	for _, bad := range []cloneRequest{{Account: "bob", Domain: q.Domain}, {Account: "alice", Domain: "foreign.test"}} {
		if verifyClonePackage(t.Context(), f, bad, m) == nil {
			t.Fatal("foreign package accepted")
		}
	}
	m.Digest = token()
	if verifyClonePackage(t.Context(), f, q, m) == nil {
		t.Fatal("bad digest")
	}
	for _, n := range []string{"cpmove-alice/homedir/../escape", "cpmove-bob/mail", "cpmove-alice/homedir/link/child", "cpmove-alice/homedir"} {
		var raw bytes.Buffer
		tw := tar.NewWriter(&raw)
		for _, dir := range []string{"cpmove-alice/", "cpmove-alice/cp/", "cpmove-alice/homedir/"} {
			must(t, tw.WriteHeader(&tar.Header{Name: dir, Typeflag: tar.TypeDir}))
		}
		contents := "DNS=" + q.Domain + "\n"
		must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/cp/alice", Typeflag: tar.TypeReg, Size: int64(len(contents))}))
		_, err = tw.Write([]byte(contents))
		must(t, err)
		must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/homedir/link", Typeflag: tar.TypeSymlink, Linkname: "safe"}))
		must(t, tw.WriteHeader(&tar.Header{Name: n, Typeflag: tar.TypeReg}))
		must(t, tw.Close())
		must(t, f.Truncate(0))
		_, err = f.WriteAt(raw.Bytes(), 0)
		must(t, err)
		if verifyClonePackage(t.Context(), f, q, cloneManifest{int64(raw.Len()), cloneHash(raw.Bytes())}) == nil {
			t.Fatal(n)
		}
	}
}

func TestCloneAuthority(t *testing.T) {
	p := clonePermit{Receiver: token(), Accounts: []string{"alice"}}
	q := cloneRequest{Run: token(), Account: "alice", Source: token(), Receiver: p.Receiver, Domain: "alice.example.test"}
	r := cloneReceipt{Origin: "east", Source: q.Source, Receiver: q.Receiver, Domain: q.Domain}
	if !p.accepts(q) || !r.allows("east", q) {
		t.Fatal("new clone")
	}
	r.Target.Name = "alice"
	if r.allows("east", q) {
		t.Fatal("unapproved refresh")
	}
	q.Refresh = true
	if p.accepts(q) {
		t.Fatal("receiver refresh not granted")
	}
	p.Refresh = true
	if !p.accepts(q) || !r.allows("east", q) {
		t.Fatal("refresh")
	}
	for _, change := range []func(*cloneRequest){func(q *cloneRequest) { q.Source = token() }, func(q *cloneRequest) { q.Receiver = token() }, func(q *cloneRequest) { q.Account = "bob" }, func(q *cloneRequest) { q.Domain = "other.example.test" }, func(q *cloneRequest) { q.Package = "bad\npath" }} {
		v := q
		change(&v)
		if p.accepts(v) && r.allows("east", v) {
			t.Fatal("accepted changed identity")
		}
	}
	r.Pending = true
	if r.allows("east", q) {
		t.Fatal("pending transfer replayed")
	}
	r.Pending = false
	r.Run = q.Run
	if r.allows("east", q) {
		t.Fatal("same transfer replayed")
	}
}

func TestCloneQueueAndRecovery(t *testing.T) {
	g := GroupJob{Plan: BackupPlan{ID: token(), Name: "Clone", Scope: CaptureScope{Parts: []string{"account"}}}, Version: token(), Clone: &cloneSpec{Peer: "standby", Version: token()}, Filter: GroupFilter{Status: "active", All: true}}
	if !g.validClone() {
		t.Fatal("valid definition")
	}
	b, err := json.Marshal([]GroupJob{g})
	must(t, err)
	_, err = parseGroupBook(b)
	must(t, err)
	for _, skip := range [][]string{{"mailconfig"}, {"--users"}, {"ftp", "ftp"}} {
		g.Clone.Skip = skip
		if g.validClone() {
			t.Fatal("bad skip list")
		}
	}
	g.Clone.Skip = nil
	tenant, err := openTenant(Repository{Work: t.TempDir()})
	must(t, err)
	must(t, tenant.queueGroup(g, groupMember{}, "daily", time.Now(), groupRun{}))
	must(t, tenant.queueGroup(g, groupMember{}, "daily", time.Now(), groupRun{}))
	state := tenant.view()
	if len(state.Jobs) != 1 {
		t.Fatal("duplicate scheduled clone")
	}
	j := &state.Jobs[0]
	if !j.usesBackupWorker() || j.capture() || j.hookEvent() != "clone" || j.RetryLimit != 0 {
		t.Fatal("wrong queue policy")
	}
	j.Stage = "applyClone"
	j.State = "Running"
	if !j.committing() {
		t.Fatal("cancellable transfer")
	}
	must(t, tenant.save(state))
	reopened, err := openTenant(tenant.repo)
	must(t, err)
	after := reopened.view().Jobs[0]
	if after.State != "Interrupted" || !after.Unconfirmed || after.Problem != cloneUnconfirmed.Error() {
		t.Fatal("ambiguous transfer lost")
	}
}

func TestCloneMonitor(t *testing.T) {
	now := time.Now().UTC()
	tnt := &Tenant{repo: Repository{Account: Account{ID: token()}}}
	g := GroupJob{Version: token(), Plan: BackupPlan{ID: token(), Name: "Standby", Monitor: backupMonitor{GapMinutes: 60}}, Clone: &cloneSpec{Peer: "standby"}}
	g.Report = &GroupReport{Members: []monitoredMember{{Account: "alice", Binding: tnt.repo.ID, Since: now.Add(-time.Hour)}}}
	tnt.state.Points = []Point{{PlanID: g.Plan.ID, Time: now}}
	view := func() monitorView { return monitorJobs(map[string]*Tenant{"alice": tnt}, []GroupJob{g}, now) }
	v := view()
	if v.Critical != 1 || !v.Rows[0].Clone || v.Rows[0].Alerts[0] != "missingClone" {
		t.Fatal("a backup hid a missing clone", v)
	}
	j := monitorJournal{Open: v.active}
	_, notice := j.reserve(monitorDelivery{Frequency: "immediate", Revision: token(), Email: "ops@example.test", Changed: now.Add(-time.Hour)}, now)
	if notice.Missing != 0 || notice.MissingClones != 1 || notice.count() != 1 {
		t.Fatal("incorrect clone notice", notice)
	}
	tnt.state.LastClone = map[string]cloneStamp{g.Plan.ID: {g.Version, now}}
	if view().Critical != 0 {
		t.Fatal("successful handoff did not clear monitor")
	}
	g.Version = token()
	if view().Critical != 1 {
		t.Fatal("edited job inherited an old destination's result")
	}
}

func TestCloneEncryptedCache(t *testing.T) {
	dir := t.TempDir()
	key := cloneCacheKey{}
	must(t, key.reserve(3))
	first := bytes.Clone(key.Key)
	must(t, key.reserve(1))
	if key.Reserved != 4 || !bytes.Equal(key.Key, first) {
		t.Fatal("cache key not reused")
	}
	key.Reserved = (1 << 31) - 1
	must(t, key.reserve(2))
	if key.Reserved != 2 || bytes.Equal(key.Key, first) {
		t.Fatal("GCM invocation budget not rotated")
	}
	block, err := aes.NewCipher(key.Key)
	must(t, err)
	aead, err := cipher.NewGCMWithRandomNonce(block)
	must(t, err)
	f, err := os.CreateTemp(dir, "cache")
	must(t, err)
	defer f.Close()
	q := cloneRequest{Source: token(), Receiver: token(), Account: "alice", Domain: "alice.example.test"}
	c := newCloneCache(f, aead, q)
	payload := bytes.Repeat([]byte("synthetic-login!"), cloneBlock/16)
	_, err = c.WriteAt(payload, 0)
	must(t, err)
	_, err = c.WriteAt(payload[:512], cloneBlock)
	must(t, err)
	must(t, c.Truncate(cloneBlock+512))
	raw, err := os.ReadFile(f.Name())
	must(t, err)
	if bytes.Contains(raw, payload[:16]) || len(raw) != cloneBlock+512+2*aead.Overhead() {
		t.Fatal("readable or truncated cache")
	}
	out := make([]byte, cloneBlock)
	if n, err := c.ReadAt(out, 0); err != nil || n != len(payload) || !bytes.Equal(payload, out) {
		t.Fatal("readback", err)
	}
	other := q
	other.Source = token()
	if _, err := newCloneCache(f, aead, other).ReadAt(out, 0); !errors.Is(err, io.EOF) {
		t.Fatal("cross-source cache reuse")
	}
	_, err = f.WriteAt(raw[:cloneBlock+aead.Overhead()], int64(cloneBlock+aead.Overhead()))
	must(t, err)
	if _, err := c.ReadAt(out, cloneBlock); !errors.Is(err, io.EOF) {
		t.Fatal("relocated cache reused")
	}
	raw[53] ^= 1
	_, err = f.WriteAt(raw[:64], 0)
	must(t, err)
	if _, err := c.ReadAt(out, 0); !errors.Is(err, io.EOF) {
		t.Fatal("damaged cache reused")
	}
}
