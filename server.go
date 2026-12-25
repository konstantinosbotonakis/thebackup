package main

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
	"time"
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
	limits      QueueLimits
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

func serve(ctx context.Context, pilots []string) error {
	limits, err := loadLimits()
	if err != nil {
		return err
	}
	svc := Service{deleted: deletedStore{wake: make(chan struct{}, 1)}, newAccounts: newAccountStore{wake: make(chan struct{}, 1)}, limits: limits, vaultWake: make(chan struct{}, 1), tenants: map[string]*Tenant{}, wake: make(chan struct{}, 1), reads: make(chan struct{}, 3)}
	policy, err := loadFactors(configDir)
	if err != nil {
		return errors.New("invalid or unreadable two-factor policy")
	}
	svc.factors = newMFAStore(policy)
	notices, err := loadNotices(configDir)
	if err != nil {
		return errors.New("invalid or unreadable privacy notices")
	}
	svc.notices.current.Store(&notices)
	svc.activity.policy, err = loadActivity(configDir)
	if err != nil {
		svc.activity.unavailable = true
		svc.activity.policy = activityPolicy{QueueHours: 48}
		log.Print(activityUnavailable)
	}
	defaults, err := loadResellerPolicy(configDir)
	if err != nil {
		return errors.New("invalid reseller defaults")
	}
	svc.resellers.current.Store(&defaults)
	if err = svc.monitors.start(); err != nil {
		// Monitor state is independent of the backup and recovery queue.
		svc.monitors.unavailable = true
		log.Print(monitorUnavailable)
	}
	if err = svc.newAccounts.open(); err != nil {
		svc.newAccounts.rule = nil
		log.Printf("new accounts stay off. Their saved setting is unreadable: %v", err)
	}
	if err = svc.deleted.open(deletedPath); err != nil {
		svc.deleted.unavailable = true
		log.Printf("the rule for deleted accounts is unreadable, nothing is deleted: %v", err)
	}
	svc.hooks.book, err = loadHooks(configDir)
	if err != nil {
		return errors.New("invalid or unreadable automation hooks")
	}
	svc.conditions.policy, err = loadConditions(configDir)
	if err != nil {
		return errors.New("invalid or unreadable restore conditions")
	}
	book, err := loadGroups(configDir)
	if err != nil {
		return err
	}
	svc.groups.jobs, svc.groups.filters = book.Jobs, book.Filters
	svc.groups.wake = make(chan struct{}, 1)
	files, err := filepath.Glob(configDir + "/*.json")
	if err != nil {
		return err
	}
	if len(pilots) > 0 {
		svc.pilot = pilotAccounts{}
		waiting := map[string]bool{}
		for _, name := range pilots {
			name, returning := strings.CutPrefix(name, "+")
			who, owner, e := identify(name)
			if returning {
				who = Identity{}
			} else if e != nil || owner != "root" {
				return denied
			}
			svc.pilot[name], waiting[name] = who, !returning
		}
		// Each named account is enrolled and no other one is.
		for _, f := range files {
			name := strings.TrimSuffix(filepath.Base(f), ".json")
			if _, named := svc.pilot[name]; !named {
				return denied
			}
			waiting[name] = false
		}
		if slices.Contains(slices.Collect(maps.Values(waiting)), true) || len(book.Jobs) > 0 || len(svc.hooks.book.Items) > 0 {
			return denied
		}
	}
	ids := map[string]bool{}
	for _, p := range files {
		a, err := loadAccount(strings.TrimSuffix(filepath.Base(p), ".json"))
		if err != nil {
			return err
		}
		if err := private(keyPath(a), false); err != nil {
			return err
		}
		for _, generation := range a.generations() {
			for _, id := range generation.keyIDs() {
				if ids[id] {
					return errors.New("duplicate repository identity")
				}
				ids[id] = true
			}
		}
		r, err := repository(a)
		if err != nil {
			return err
		}
		t, err := svc.managedTenant(r)
		if err != nil {
			return err
		}
		who := svc.pilot[a.Name]
		if svc.pilot != nil && (who != (Identity{}) && (a.Identity != who || a.Held != nil) || a.Directory != "" || a.Reseller != nil || len(a.History) != 0 || len(t.state.Plans) != 0) {
			return denied
		}
		svc.tenants[a.Name] = t
	}
	if err = svc.orphans.open(orphanFile); err != nil {
		svc.orphans.unavailable = true
		log.Print(orphanUnavailable)
	}
	if err = svc.loadRuns(runPath); err != nil {
		return errors.New("invalid or unreadable shared job receipts")
	}
	if st, err := os.Lstat(socket); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return invalid
		}
		if err = os.Remove(socket); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()
	if err = os.Chmod(socket, 0666); err != nil {
		return err
	}
	guests := &fairListener{UnixListener: listener, users: map[uint32]int{}}
	server := http.Server{Handler: &svc, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Minute, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, peerKey{}, c.(*peerConn).uid)
		}}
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
	go func() { svc.groupLoop(run); close(groupDone) }()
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
