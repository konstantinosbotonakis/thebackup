package clone

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestCloneTransfer(t *testing.T) {
	data := bytes.Repeat([]byte{7}, (cloneBatch+1)*cloneBlock+512)
	f, err := os.CreateTemp(t.TempDir(), "incoming")
	testkit.Must(t, err)
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sync := func(sent int64) {
		t.Helper()
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		end, _ := ctx.Deadline()
		testkit.Must(t, a.SetDeadline(end))
		testkit.Must(t, b.SetDeadline(end))
		stats := job.CloneStats{Bytes: int64(len(data))}
		m := cloneManifest{stats.Bytes, cloneHash(data)}
		done := make(chan error, 1)
		go func() { done <- (Wire{a, a}).receiveBlocks(ctx, f, m); a.Close() }()
		testkit.Must(t, (Wire{b, b}).SendBlocks(ctx, bytes.NewReader(data), &stats))
		testkit.Must(t, <-done)
		if stats.Sent != sent {
			t.Fatalf("sent %d bytes, want %d", stats.Sent, sent)
		}
		check, err := os.ReadFile(f.Name())
		testkit.Must(t, err)
		if !bytes.Equal(check, data) {
			t.Fatal("data mismatch")
		}
	}
	sync(int64(len(data)))
	sync(0)
	data[cloneBlock+1]++
	sync(cloneBlock)
	testkit.Must(t, f.Truncate(3*cloneBlock+14))
	sync(int64(len(data) - 3*cloneBlock))
	data = data[:cloneBlock]
	sync(0)
}

func TestCloneCorruptStream(t *testing.T) {
	var buf bytes.Buffer
	dst, err := os.CreateTemp(t.TempDir(), "partial")
	testkit.Must(t, err)
	defer dst.Close()
	block := make([]byte, 1024)
	m := cloneManifest{1024, cloneHash(block)}
	w := Wire{&buf, &buf}
	testkit.Must(t, w.Send([]string{m.Digest}))
	block[0] = 1
	buf.Write(block)
	if err = (Wire{&buf, io.Discard}).receiveBlocks(t.Context(), dst, m); !errors.Is(err, refuse.Invalid) {
		t.Fatal("bad block accepted", err)
	}
	for _, raw := range [][]byte{{0xff, 0xff, 0xff, 0xff}, {0, 0, 0, 0}, {0, 0, 0, 8, '{'}} {
		var q Request
		if (Wire{bytes.NewReader(raw), io.Discard}).Receive(&q) == nil {
			t.Fatal("bad frame")
		}
	}
}

func TestClonePackage(t *testing.T) {
	src := t.TempDir()
	put := func(p, s string) {
		f := filepath.Join(src, p)
		testkit.Must(t, os.MkdirAll(filepath.Dir(f), 0700))
		testkit.Must(t, os.WriteFile(f, []byte(s), 0600))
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
	for n, target := range map[string]string{"linked": "live.txt", "abs": "/etc/passwd", "escape": "../../other", "public_html/storage": "../blog", "public_html/media": "/home/alice/blog", "neighbour": "/home/alice2/blog", "public_html/up": "../../x", "dots": "/home/alice/../bob"} {
		testkit.Must(t, os.Symlink(target, filepath.Join(src, "homedir", n)))
	}
	q := Request{Account: "alice", Domain: "alice.example.test"}
	f, err := os.CreateTemp(t.TempDir(), "stage")
	testkit.Must(t, err)
	defer f.Close()
	var stats job.CloneStats
	var buf bytes.Buffer
	rules := tarRules{spec: groups.CloneSpec{Skip: []string{"mail", "mysql", "cron"}}, exclude: []string{"logs", "*.log", "**/.cache"}, home: "/home/alice"}
	testkit.Must(t, writeCloneTar(t.Context(), src, "cpmove-alice", rules, &buf, &stats))
	if stats.Skipped != 5 {
		t.Fatal("unsafe link accounting", stats.Skipped)
	}
	_, err = f.Write(buf.Bytes())
	testkit.Must(t, err)
	m := cloneManifest{int64(buf.Len()), cloneHash(buf.Bytes())}
	testkit.Must(t, verifyClonePackage(t.Context(), f, q, m))
	if bytes.Contains(buf.Bytes(), []byte("omit")) || !bytes.Contains(buf.Bytes(), []byte("structure")) || !bytes.Contains(buf.Bytes(), []byte("linked")) {
		t.Fatal("wrong selection")
	}
	for _, bad := range []Request{{Account: "bob", Domain: q.Domain}, {Account: "alice", Domain: "foreign.test"}} {
		if verifyClonePackage(t.Context(), f, bad, m) == nil {
			t.Fatal("foreign package accepted")
		}
	}
	m.Digest = system.Token()
	if verifyClonePackage(t.Context(), f, q, m) == nil {
		t.Fatal("bad digest")
	}
	for _, n := range []string{"cpmove-alice/homedir/../escape", "cpmove-bob/mail", "cpmove-alice/homedir/link/child", "cpmove-alice/homedir"} {
		var raw bytes.Buffer
		tw := tar.NewWriter(&raw)
		for _, dir := range []string{"cpmove-alice/", "cpmove-alice/cp/", "cpmove-alice/homedir/"} {
			testkit.Must(t, tw.WriteHeader(&tar.Header{Name: dir, Typeflag: tar.TypeDir}))
		}
		contents := "DNS=" + q.Domain + "\n"
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/cp/alice", Typeflag: tar.TypeReg, Size: int64(len(contents))}))
		_, err = tw.Write([]byte(contents))
		testkit.Must(t, err)
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/homedir/link", Typeflag: tar.TypeSymlink, Linkname: "safe"}))
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: n, Typeflag: tar.TypeReg}))
		testkit.Must(t, tw.Close())
		testkit.Must(t, f.Truncate(0))
		_, err = f.WriteAt(raw.Bytes(), 0)
		testkit.Must(t, err)
		if verifyClonePackage(t.Context(), f, q, cloneManifest{int64(raw.Len()), cloneHash(raw.Bytes())}) == nil {
			t.Fatal(n)
		}
	}
}

// Old websites have names in other encodings. Linux keeps them as they are.
func TestCloneUnusualNames(t *testing.T) {
	src := t.TempDir()
	want := map[string]string{"site/notes\n\\.txt": "odd", "storage": "../blog", "media": "/home/alice/blog"}
	site := filepath.Join(src, "homedir/public_html")
	testkit.Must(t, os.MkdirAll(filepath.Join(site, "site"), 0700))
	testkit.Must(t, os.MkdirAll(filepath.Join(src, "cp"), 0700))
	testkit.Must(t, os.WriteFile(filepath.Join(src, "cp/alice"), []byte("DNS=alice.example.test\n"), 0600))
	testkit.Must(t, os.WriteFile(filepath.Join(site, "site/notes\n\\.txt"), []byte("odd"), 0600))
	greek := filepath.Join(site, "\xea\xe1") // ISO-8859-7
	if err := os.Mkdir(greek, 0700); err == nil {
		testkit.Must(t, os.WriteFile(filepath.Join(greek, "\xe5\xe9.jpg"), []byte("photo"), 0600))
		want["\xea\xe1/\xe5\xe9.jpg"] = "photo"
	} else if runtime.GOOS == "linux" {
		t.Fatal(err)
	}
	testkit.Must(t, os.Symlink("../blog", filepath.Join(site, "storage")))
	testkit.Must(t, os.Symlink("/home/alice/blog", filepath.Join(site, "media")))
	var buf bytes.Buffer
	var stats job.CloneStats
	rules := tarRules{home: "/home/alice"}
	testkit.Must(t, writeCloneTar(t.Context(), src, "cpmove-alice", rules, &buf, &stats))
	got := map[string]string{}
	for tr := tar.NewReader(bytes.NewReader(buf.Bytes())); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		testkit.Must(t, err)
		data, err := io.ReadAll(tr)
		testkit.Must(t, err)
		if name, ok := strings.CutPrefix(h.Name, "cpmove-alice/homedir/public_html/"); ok && h.Typeflag != tar.TypeDir {
			got[name] = h.Linkname + string(data)
		}
	}
	if !maps.Equal(got, want) || stats.Skipped != 0 {
		t.Fatalf("%q, skipped %d", got, stats.Skipped)
	}
	f, err := os.CreateTemp(t.TempDir(), "stage")
	testkit.Must(t, err)
	defer f.Close()
	_, err = f.Write(buf.Bytes())
	testkit.Must(t, err)
	testkit.Must(t, verifyClonePackage(t.Context(), f, Request{Account: "alice", Domain: "alice.example.test"}, cloneManifest{int64(buf.Len()), cloneHash(buf.Bytes())}))
	// Version 0.1.0 gets the links it understands, or a clear refusal.
	rules.strict = true
	if writeCloneTar(t.Context(), src, "cpmove-alice", rules, io.Discard, new(job.CloneStats)) == nil {
		t.Fatal("an older receiver refuses these names")
	}
	rules.exclude = []string{"public_html/site", "public_html/\xea*"}
	testkit.Must(t, writeCloneTar(t.Context(), src, "cpmove-alice", rules, io.Discard, &stats))
	if stats.Skipped != 2 {
		t.Fatal("links for an older receiver", stats.Skipped)
	}
}

func TestCloneSilentSource(t *testing.T) {
	var ends [2]int // Like the ones of a new process, in blocking mode.
	testkit.Must(t, syscall.Pipe(ends[:]))
	r, w := os.NewFile(uintptr(ends[0]), "in"), os.NewFile(uintptr(ends[1]), "out")
	defer r.Close()
	defer w.Close()
	in, err := openStream(r)
	testkit.Must(t, err)
	defer func(old time.Duration) { cloneIdleLimit = old }(cloneIdleLimit)
	cloneIdleLimit = 50 * time.Millisecond
	testkit.Must(t, (Wire{nil, w}).Send(Request{Account: "alice"}))
	var q Request
	testkit.Must(t, (Wire{in, nil}).Receive(&q))
	if err = (Wire{in, nil}).Receive(&q); q.Account != "alice" || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("a silent source keeps the account locked", err)
	}
}

// The receiver writes its answers to standard output. A source that is gone must
// end with an error there, not with the end of the process before its cleanup.
func TestCloneLostSource(t *testing.T) {
	const child = "TEST_CLONE_LOST_SOURCE"
	if os.Getenv(child) != "" {
		out, err := openStream(os.Stdout)
		if err == nil {
			err = (Wire{nil, out}).Send(Reply{State: "verified"})
		}
		if !errors.Is(err, syscall.EPIPE) {
			os.Exit(3)
		}
		os.Exit(0)
	}
	r, w, err := os.Pipe()
	testkit.Must(t, err)
	testkit.Must(t, r.Close())
	defer w.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCloneLostSource$")
	cmd.Env = append(os.Environ(), child+"=1")
	cmd.Stdout = w
	if err = cmd.Run(); err != nil {
		t.Fatal("the receiver ended before its cleanup:", err)
	}
}

func TestCloneAnswers(t *testing.T) {
	run := system.Token()
	for state, want := range map[string]error{"ready": nil, "refused": Conflict, "space": NoRoom, "invalid": refuse.AccountPackageInvalid, "pending": Unconfirmed, "verified": Unavailable} {
		var line bytes.Buffer
		testkit.Must(t, (Wire{nil, &line}).Send(Reply{state, run}))
		if err := (Wire{&line, nil}).Expect(run, "ready"); err != want {
			t.Error(state, err)
		}
	}
}

func TestCloneAuthority(t *testing.T) {
	p := clonePermit{Receiver: system.Token(), Accounts: []string{"alice"}}
	q := Request{Run: system.Token(), Account: "alice", Source: system.Token(), Receiver: p.Receiver, Domain: "alice.example.test"}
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
	for _, change := range []func(*Request){func(q *Request) { q.Source = system.Token() }, func(q *Request) { q.Receiver = system.Token() }, func(q *Request) { q.Account = "bob" }, func(q *Request) { q.Domain = "other.example.test" }, func(q *Request) { q.Package = "bad\npath" }} {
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

// A receipt binds an account from the moment cPanel gets its package, not
// before. Otherwise one failed attempt would refuse a new owner for good.
func TestCloneReceiptBeforeFirstAccount(t *testing.T) {
	q := Request{Run: system.Token(), Account: "alice", Source: system.Token(), Receiver: system.Token(), Domain: "alice.example.test", Refresh: true}
	old := cloneReceipt{Origin: "west", Receiver: system.Token(), Source: system.Token(), Domain: "old.example.test", Staging: true}
	for _, tc := range []struct {
		name string
		edit func(*cloneReceipt)
		want bool
	}{
		{"nothing created", func(*cloneReceipt) {}, true},
		{"unresolved transfer", func(r *cloneReceipt) { r.Pending, r.Run = true, system.Token() }, false},
		{"account created", func(r *cloneReceipt) { r.Target.Name = "alice" }, false},
	} {
		r := old
		tc.edit(&r)
		before := r
		r.rebind("east", q)
		if r.allows("east", q) != tc.want || !tc.want && r != before || !r.Staging {
			t.Error(tc.name, r)
		}
	}
}

func TestCloneEncryptedCache(t *testing.T) {
	dir := t.TempDir()
	key := cloneCacheKey{}
	testkit.Must(t, key.reserve(3))
	first := bytes.Clone(key.Key)
	testkit.Must(t, key.reserve(1))
	if key.Reserved != 4 || !bytes.Equal(key.Key, first) {
		t.Fatal("cache key not reused")
	}
	key.Reserved = (1 << 31) - 1
	testkit.Must(t, key.reserve(2))
	if key.Reserved != 2 || bytes.Equal(key.Key, first) {
		t.Fatal("GCM invocation budget not rotated")
	}
	block, err := aes.NewCipher(key.Key)
	testkit.Must(t, err)
	aead, err := cipher.NewGCMWithRandomNonce(block)
	testkit.Must(t, err)
	f, err := os.CreateTemp(dir, "cache")
	testkit.Must(t, err)
	defer f.Close()
	q := Request{Source: system.Token(), Receiver: system.Token(), Account: "alice", Domain: "alice.example.test"}
	c := newCloneCache(f, aead, q)
	payload := bytes.Repeat([]byte("synthetic-login!"), cloneBlock/16)
	_, err = c.WriteAt(payload, 0)
	testkit.Must(t, err)
	_, err = c.WriteAt(payload[:512], cloneBlock)
	testkit.Must(t, err)
	testkit.Must(t, c.Truncate(cloneBlock+512))
	raw, err := os.ReadFile(f.Name())
	testkit.Must(t, err)
	if bytes.Contains(raw, payload[:16]) || len(raw) != cloneBlock+512+2*aead.Overhead() {
		t.Fatal("readable or truncated cache")
	}
	out := make([]byte, cloneBlock)
	if n, err := c.ReadAt(out, 0); err != nil || n != len(payload) || !bytes.Equal(payload, out) {
		t.Fatal("readback", err)
	}
	other := q
	other.Source = system.Token()
	if _, err := newCloneCache(f, aead, other).ReadAt(out, 0); !errors.Is(err, io.EOF) {
		t.Fatal("cross-source cache reuse")
	}
	_, err = f.WriteAt(raw[:cloneBlock+aead.Overhead()], int64(cloneBlock+aead.Overhead()))
	testkit.Must(t, err)
	if _, err := c.ReadAt(out, cloneBlock); !errors.Is(err, io.EOF) {
		t.Fatal("relocated cache reused")
	}
	raw[53] ^= 1
	_, err = f.WriteAt(raw[:64], 0)
	testkit.Must(t, err)
	if _, err := c.ReadAt(out, 0); !errors.Is(err, io.EOF) {
		t.Fatal("damaged cache reused")
	}
}
