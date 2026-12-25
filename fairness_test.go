package main

import (
	"testing"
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

func TestNames(t *testing.T) {
	for _, ok := range []string{"homedir/\xe1\xf1\xf7\xe5\xdf\xef.html", "a\\b", "two\nlines", "..x", "a/..b"} {
		if !safeName(ok) {
			t.Errorf("refused %q", ok)
		}
		if shown := shownName(ok); !validPath(shown) {
			t.Errorf("%q is shown as %q", ok, shown)
		}
	}
	for _, bad := range []string{"", ".", "..", "../x", "/x", "a//b", "a/./b", "a/../b", "a/", "a\x00b"} {
		if safeName(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}
