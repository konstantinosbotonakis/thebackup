package service

import (
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestConnectionLimits(t *testing.T) {
	l := &fairListener{users: map[uint32]int{}}
	for range connectionsPerUser {
		if !l.enter(1001) {
			t.Fatal("refused below the limit")
		}
	}
	if l.enter(1001) || !l.enter(1002) || !l.enter(0) {
		t.Fatal("limit does not belong to one user")
	}
	l.exit(1001)
	if !l.enter(1001) {
		t.Fatal("closed connection still counts")
	}
	for uid := uint32(2000); l.total < guestConnections; uid++ {
		l.enter(uid)
	}
	if l.enter(9999) || !l.enter(0) {
		t.Fatal("guests can lock out the administrator")
	}
	for uid, n := range l.users {
		for range n {
			l.exit(uid)
		}
	}
	if l.total != 0 || len(l.users) != 0 {
		t.Fatal("counts left behind", l.total, l.users)
	}
}

func TestReadSlots(t *testing.T) {
	var r readSlots
	if !r.enter(1001, 3) || r.enter(1001, 3) || !r.enter(1002, 3) || r.enter(1003, 3) || !r.enter(0, 3) {
		t.Fatal("previews are not shared fairly")
	}
	r.exit(1001)
	if !r.enter(1003, 3) {
		t.Fatal("slot not returned")
	}
}

func TestGuestWorkers(t *testing.T) {
	a, b := new(Tenant), new(Tenant)
	running := map[*Tenant]runningJob{}
	if !guestMayRun(1001, 1, running) || !guestMayRun(1001, 2, running) {
		t.Fatal("idle server refuses an account")
	}
	running[a] = runningJob{uid: 1001}
	if guestMayRun(1002, 2, running) || guestMayRun(1001, 8, running) || !guestMayRun(1002, 3, running) || !guestMayRun(0, 2, running) {
		t.Fatal("wrong share", running)
	}
	running[b] = runningJob{capture: true}
	if !guestMayRun(1002, 3, running) {
		t.Fatal("the schedule counts as a guest")
	}
}

func TestSurvive(t *testing.T) {
	after := false
	func() {
		survive("test job", func() { panic("fault") })
		after = true
	}()
	if !after {
		t.Fatal("fault escaped")
	}
}

type labListener struct{ *net.UnixListener }

func (l labListener) Accept() (net.Conn, error) {
	c, err := l.AcceptUnix()
	if err != nil {
		return nil, err
	}
	return &peerConn{c, 0, 200 * time.Millisecond, func() {}}, nil
}

// A download may take as long as it needs while the caller keeps reading. One
// who stops reading must not keep a file and a connection forever.
func TestSlowDownload(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "tb") // A socket path has to be short.
	testkit.Must(t, err)
	defer os.RemoveAll(dir)
	at := &net.UnixAddr{Name: dir + "/s", Net: "unix"}
	l, err := net.ListenUnix("unix", at)
	testkit.Must(t, err)
	const size = 1 << 20
	sent := make(chan error, 2)
	server := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.Copy(w, io.LimitReader(rand.Reader, size))
		sent <- err
	}))
	go server.Serve(labListener{l})
	defer server.Close()
	open := func() net.Conn {
		c, err := net.DialUnix("unix", nil, at)
		testkit.Must(t, err)
		_, err = io.WriteString(c, "POST / HTTP/1.0\r\n\r\n")
		testkit.Must(t, err)
		return c
	}
	slow := open()
	defer slow.Close()
	// Small pieces, because a fast computer has more waiting at each read.
	total, buf, start := 0, make([]byte, 16<<10), time.Now()
	for {
		n, err := slow.Read(buf)
		total += n
		if err == io.EOF {
			break
		}
		testkit.Must(t, err)
		// Half a second in all, however much one read brings.
		time.Sleep(time.Duration(n) * 500 * time.Millisecond / size)
	}
	if err := <-sent; err != nil || total < size || time.Since(start) < 400*time.Millisecond {
		t.Fatal("slow download cut", err, total, time.Since(start))
	}
	stopped := open()
	defer stopped.Close()
	select {
	case err := <-sent:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal("wrong end", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waits forever for a caller who does not read")
	}
}

// The same through the whole entry, with a real download.
func TestSlowFetch(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "tb")
	testkit.Must(t, err)
	defer os.RemoveAll(dir)
	at := &net.UnixAddr{Name: dir + "/s", Net: "unix"}
	l, err := net.ListenUnix("unix", at)
	testkit.Must(t, err)
	const size = 1 << 20
	s, id := entryService(), system.Token()
	alice := s.tenants["alice"]
	alice.repo.Work = dir
	alice.state.Jobs = []job.Job{{ID: id, Action: "download", State: "Completed", Finished: time.Now(), Path: "homedir", Result: "home.tar"}}
	testkit.Must(t, os.WriteFile(dir+"/download-"+id, make([]byte, size), 0600))
	server := newServer(entryOf(t, s))
	go server.Serve(labListener{l})
	defer server.Close()
	fetch := func() net.Conn {
		c, err := net.DialUnix("unix", nil, at)
		testkit.Must(t, err)
		_, err = io.WriteString(c, post("/accounts/alice/fetch", `{"ID":"`+id+`"}`))
		testkit.Must(t, err)
		return c
	}
	slow := fetch()
	defer slow.Close()
	total, buf, start := 0, make([]byte, 128<<10), time.Now()
	for {
		n, err := slow.Read(buf)
		if total == 0 && (!strings.Contains(string(buf[:n]), "Content-Length: 1048576") || !strings.Contains(string(buf[:n]), "filename=home.tar")) {
			t.Fatalf("wrong headers: %.500s", buf[:n])
		}
		total += n
		if err == io.EOF {
			break
		}
		testkit.Must(t, err)
		// Half a second for all of it, whatever size the pieces have.
		time.Sleep(time.Duration(n) * 500 * time.Millisecond / size)
	}
	if total < size || time.Since(start) < 400*time.Millisecond {
		t.Fatal("slow download cut", total, time.Since(start))
	}
	// One who stops reading loses the connection soon.
	stopped := fetch()
	defer stopped.Close()
	time.Sleep(time.Second)
	rest, err := io.ReadAll(stopped)
	if len(rest) >= size {
		t.Fatal("waits forever for a caller who does not read", err)
	}
}
