package service

import (
	"context"
	"errors"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	"thebackup/internal/system"
)

type Service struct {
	clock       clockWatch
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
	vaultStuck  atomic.Bool // The saved status hides a failure.
	registryMu  sync.Mutex
	tenants     map[string]*Tenant
	damaged     map[string]bool // Set before anything else runs.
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
	svc := Service{deleted: deletedStore{wake: make(chan struct{}, 1)}, newAccounts: newAccountStore{wake: make(chan struct{}, 1)}, limits: limits, vaultWake: make(chan struct{}, 1), tenants: map[string]*Tenant{}, damaged: map[string]bool{}, wake: make(chan struct{}, 1), reads: make(chan struct{}, 3)}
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
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, strings.TrimSuffix(filepath.Base(file), ".json"))
	}
	if names, err = finishRenames(names); err != nil {
		return err
	}
	seen := lastSeen(seenPath)
	svc.clock.opened(seen, time.Now())
	if err = svc.openAccounts(names); err != nil {
		return err
	}
	for name, t := range svc.tenants {
		who, a := svc.pilot[name], t.repo.Account
		if svc.pilot != nil && (who != (account.Identity{}) && (a.Identity != who || a.Held != nil) || a.Directory != "" || a.Reseller != nil || len(a.History) != 0 || len(t.state.Plans) != 0) {
			return refuse.Denied
		}
		t.suspended(time.Now())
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
	handler, err := svc.handler()
	if err != nil {
		return err
	}
	guests := &fairListener{UnixListener: listener, users: map[uint32]int{}}
	server := newServer(handler)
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
	loginsDone := make(chan struct{})
	go func() { svc.loginLoop(run); close(loginsDone) }()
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
	<-loginsDone
	if err != http.ErrServerClosed {
		return err
	}
	return nil
}
