package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/mfa"
	"thebackup/internal/monitor"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

type Service struct {
	deleted     deletedStore
	newAccounts newAccountStore
	pilot       pilotAccounts
	orphans     orphanStore
	activity    activityStore
	runs        runStore
	mailPages   mailboxCache
	factors     *mfaStore
	notices     noticeStore
	resellers   resellerStore
	monitors    monitorService
	hooks       hookStore
	conditions  conditionStore
	groups      groupStore
	queueMu     sync.Mutex
	limits      plan.QueueLimits
	vaultWake   chan struct{}
	registryMu  sync.Mutex
	tenants     map[string]*Tenant
	wake        chan struct{}
	reads       chan struct{}
	readers     readSlots
}

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// openAccount reads one account at the start. No key may belong to two of them.
func (s *Service) openAccount(name string, ids map[string]bool) (*Tenant, error) {
	a, err := account.LoadAccount(name)
	if err != nil {
		return nil, err
	}
	if err = system.Private(account.KeyPath(a), false); err != nil {
		return nil, err
	}
	for _, generation := range a.Generations() {
		for _, id := range generation.KeyIDs() {
			if ids[id] {
				return nil, errors.New("duplicate repository identity")
			}
			ids[id] = true
		}
	}
	r, err := storage.For(a)
	if err != nil {
		return nil, err
	}
	t, err := s.managedTenant(r)
	if err != nil {
		return nil, err
	}
	who := s.pilot[name]
	if s.pilot != nil && (who != (account.Identity{}) && (a.Identity != who || a.Held != nil) || a.Directory != "" || a.Reseller != nil || len(a.History) != 0 || len(t.state.Plans) != 0) {
		return nil, refuse.Denied
	}
	return t, nil
}

// newServer has no time limit for a whole answer. Each connection limits how
// long one write may wait.
func newServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadTimeout: 15 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, peerKey{}, c.(*peerConn).uid)
		}}
}

func Serve(ctx context.Context, pilots []string) error {
	limits, err := loadLimits()
	if err != nil {
		return err
	}
	svc := Service{deleted: deletedStore{wake: make(chan struct{}, 1)}, newAccounts: newAccountStore{wake: make(chan struct{}, 1)}, limits: limits, vaultWake: make(chan struct{}, 1), tenants: map[string]*Tenant{}, wake: make(chan struct{}, 1), reads: make(chan struct{}, 3)}
	policy, err := mfa.LoadFactors(system.ConfigDir)
	if err != nil {
		return errors.New("invalid or unreadable two-factor policy")
	}
	svc.factors = newMFAStore(policy)
	notices, err := access.LoadNotices(system.ConfigDir)
	if err != nil {
		return errors.New("invalid or unreadable privacy notices")
	}
	svc.notices.current.Store(&notices)
	svc.activity.policy, err = job.LoadActivity(system.ConfigDir)
	if err != nil {
		svc.activity.unavailable = true
		svc.activity.policy = job.ActivityPolicy{QueueHours: 48}
		log.Print(activityUnavailable)
	}
	defaults, err := access.LoadResellerPolicy(system.ConfigDir)
	if err != nil {
		return errors.New("invalid reseller defaults")
	}
	svc.resellers.current.Store(&defaults)
	if err = svc.monitors.start(); err != nil {
		// Monitor state is independent of the backup and recovery queue.
		svc.monitors.unavailable = true
		log.Print(monitor.Unavailable)
	}
	if err = svc.newAccounts.open(); err != nil {
		svc.newAccounts.rule = nil
		log.Printf("new accounts stay off. Their saved setting is unreadable: %v", err)
	}
	if err = svc.deleted.open(deletedPath); err != nil {
		svc.deleted.unavailable = true
		log.Printf("the rule for deleted accounts is unreadable, nothing is deleted: %v", err)
	}
	svc.hooks.book, err = hooks.LoadHooks(system.ConfigDir)
	if err != nil {
		return errors.New("invalid or unreadable automation hooks")
	}
	svc.conditions.policy, err = access.LoadConditions(system.ConfigDir)
	if err != nil {
		return errors.New("invalid or unreadable restore conditions")
	}
	book, err := groups.LoadGroups(system.ConfigDir)
	if err != nil {
		return err
	}
	svc.groups.jobs, svc.groups.filters = book.Jobs, book.Filters
	svc.groups.wake = make(chan struct{}, 1)
	files, err := filepath.Glob(system.ConfigDir + "/*.json")
	if err != nil {
		return err
	}
	if len(pilots) > 0 {
		svc.pilot = pilotAccounts{}
		waiting := map[string]bool{}
		for _, name := range pilots {
			name, returning := strings.CutPrefix(name, "+")
			who, owner, e := account.Identify(name)
			if returning {
				who = account.Identity{}
			} else if e != nil || owner != "root" {
				return refuse.Denied
			}
			svc.pilot[name], waiting[name] = who, !returning
		}
		// Each named account is enrolled and no other one is.
		for _, f := range files {
			name := strings.TrimSuffix(filepath.Base(f), ".json")
			if _, named := svc.pilot[name]; !named {
				return refuse.Denied
			}
			waiting[name] = false
		}
		if slices.Contains(slices.Collect(maps.Values(waiting)), true) || len(book.Jobs) > 0 || len(svc.hooks.book.Items) > 0 {
			return refuse.Denied
		}
	}
	seen := lastSeen(seenPath)
	ids := map[string]bool{}
	for _, p := range files {
		name := strings.TrimSuffix(filepath.Base(p), ".json")
		t, err := svc.openAccount(name, ids)
		if err != nil {
			// The log has to name the account. There can be a thousand of them.
			return fmt.Errorf("account %s: %w", name, err)
		}
		t.state.Seen = seen
		t.suspended(time.Now())
		svc.tenants[name] = t
	}
	if err = svc.orphans.open(orphanFile); err != nil {
		svc.orphans.unavailable = true
		log.Print(orphanUnavailable)
	}
	if err = svc.loadRuns(runPath); err != nil {
		return errors.New("invalid or unreadable shared job receipts")
	}
	if st, err := os.Lstat(system.Socket); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return refuse.Invalid
		}
		if err = os.Remove(system.Socket); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: system.Socket, Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()
	if err = os.Chmod(system.Socket, 0666); err != nil {
		return err
	}
	guests := &fairListener{UnixListener: listener, users: map[uint32]int{}}
	server := newServer(&svc)
	run, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	vaultDone := make(chan struct{})
	orphanDone := make(chan struct{})
	go func() {
		if svc.pilot == nil {
			svc.orphanLoop(run)
		}
		close(orphanDone)
	}()
	newDone := make(chan struct{})
	go func() {
		if svc.pilot == nil {
			svc.newAccountLoop(run)
		}
		close(newDone)
	}()
	deletedDone := make(chan struct{})
	go func() {
		if svc.pilot == nil {
			svc.deletedLoop(run)
		}
		close(deletedDone)
	}()
	activityDone := make(chan struct{})
	go func() { svc.activityLoop(run); close(activityDone) }()
	monitorDone := make(chan struct{})
	go func() { svc.monitorLoop(run); close(monitorDone) }()
	groupDone := make(chan struct{})
	go func() { svc.groupLoop(run, seen); close(groupDone) }()
	go func() {
		svc.vaultLoop(run)
		close(vaultDone)
	}()
	go func() { svc.work(run); close(done) }()
	go func() { <-ctx.Done(); server.Close() }()
	err = server.Serve(guests)
	stop()
	<-done
	<-vaultDone
	<-groupDone
	<-monitorDone
	<-activityDone
	<-orphanDone
	<-newDone
	<-deletedDone
	if err != http.ErrServerClosed {
		return err
	}
	return nil
}
