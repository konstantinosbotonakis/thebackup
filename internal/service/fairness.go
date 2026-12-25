package service

import (
	"log"
	"net"
	"runtime/debug"
	"sync"
	"time"

	"thebackup/internal/system"
)

// One account must not use up what every account shares. Root is never limited.
const (
	connectionsPerUser = 32
	guestConnections   = 1024
	guestMinutes       = 3 * 60
	callerPatience     = 5 * time.Minute
)

// fairListener caps the open connections of each local user. Anybody on the
// server can connect, and every connection costs one of the service's files.
type fairListener struct {
	*net.UnixListener
	mu    sync.Mutex
	users map[uint32]int
	total int
}

type peerConn struct {
	*net.UnixConn
	uid      uint32
	patience time.Duration
	leave    func()
}

// Write gives up on a caller who stopped taking data. A limit for the whole
// answer would cut a large download over a slow line.
func (c *peerConn) Write(p []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(c.patience)); err != nil {
		return 0, err
	}
	return c.UnixConn.Write(p)
}

func (c *peerConn) Close() error {
	c.leave()
	return c.UnixConn.Close()
}

func (l *fairListener) Accept() (net.Conn, error) {
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		uid, err := system.Peer(c)
		if err != nil || !l.enter(uid) {
			c.Close()
			continue
		}
		return &peerConn{c, uid, callerPatience, sync.OnceFunc(func() { l.exit(uid) })}, nil
	}
}

func (l *fairListener) enter(uid uint32) bool {
	if uid == 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.users[uid] >= connectionsPerUser || l.total >= guestConnections {
		return false
	}
	l.users[uid]++
	l.total++
	return true
}

func (l *fairListener) exit(uid uint32) {
	if uid == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	if l.users[uid]--; l.users[uid] == 0 {
		delete(l.users, uid)
	}
}

// readSlots limits expensive previews. Accounts share all but one slot and
// each caller gets one at a time, so the administrator can always read.
type readSlots struct {
	mu     sync.Mutex
	guests map[uint32]bool
}

func (r *readSlots) enter(uid uint32, slots int) bool {
	if uid == 0 {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.guests[uid] || len(r.guests) >= slots-1 {
		return false
	}
	if r.guests == nil {
		r.guests = map[uint32]bool{}
	}
	r.guests[uid] = true
	return true
}

func (r *readSlots) exit(uid uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.guests, uid)
}

// runningJob describes an occupied worker.
type runningJob struct {
	capture bool
	uid     uint32
}

// guestMayRun keeps one worker for the administrator's jobs and the schedule.
// A caller with several accounts still gets one worker at a time.
func guestMayRun(uid uint32, workers int, running map[*Tenant]runningJob) bool {
	if uid == 0 {
		return true
	}
	guests := 0
	for _, r := range running {
		if r.uid == uid {
			return false
		}
		if r.uid != 0 {
			guests++
		}
	}
	return guests < max(1, workers-1)
}

// survive keeps a fault in one job away from every other job. The stack goes
// to the service log.
func survive(what string, work func()) {
	defer func() {
		if fault := recover(); fault != nil {
			log.Printf("%s stopped by an internal fault: %v\n%s", what, fault, debug.Stack())
		}
	}()
	work()
}
