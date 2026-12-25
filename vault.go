package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Allowlist the portable settings. A recovery must never requeue an
// interrupted operation or inherit a download, preview or temporary login.
type savedPolicy struct {
	Off                                                       bool       `json:",omitempty"`
	MailRules                                                 routeFlags `json:",omitzero"`
	MySQLReplace, PostgresReplace                             bool       `json:",omitempty"`
	LockDays                                                  int        `json:",omitempty"`
	MySQLUsers, PostgresUsers                                 bool
	Monitor                                                   backupMonitor `json:",omitzero"`
	Format                                                    archiveFormat `json:",omitempty"`
	ForwardRecovery, DomainForwardRecovery                    bool
	Tags                                                      []string `json:",omitempty"`
	QueuePolicy                                               QueuePolicy
	HadPoints                                                 bool
	Origins                                                   map[string]string `json:",omitempty"`
	Plans                                                     []BackupPlan
	Calendar                                                  Calendar
	Schedule                                                  string
	Retention                                                 Retention
	Notes                                                     map[string]Annotation
	OnDemand, OriginalRestore, DatabaseRecovery, MailRecovery bool
	PostgresRecovery                                          bool
	DNSRecovery, CronRecovery, SSLRecovery, FTPRecovery       bool
	MailboxRecovery, MailboxRestrictions                      bool
	AlertEmail                                                string
}

type recoveryHold struct {
	LocalState string `json:",omitempty"`
	Rebuilt    bool   `json:",omitempty"`
	Snapshot   string
	Policy     savedPolicy
}

const manifestName = "thebackup-recovery"

type vaultManifest struct {
	Schema  int
	Created time.Time
	// Policies are keyed by the stable repository identity, not username.
	Policies map[string]savedPolicy
	Files    map[string]string
}

func portable(s State) savedPolicy {
	p := savedPolicy{Off: s.Off, MailRules: s.MailRules, MySQLReplace: s.MySQLReplace, PostgresReplace: s.PostgresReplace, LockDays: s.LockDays, Monitor: s.Monitor, Format: s.Format, ForwardRecovery: s.ForwardRecovery, DomainForwardRecovery: s.DomainForwardRecovery, Tags: slices.Clone(s.Tags), QueuePolicy: s.QueuePolicy, HadPoints: len(s.Points) > 0, Calendar: s.Calendar, Schedule: s.Schedule, Retention: s.Retention, Notes: maps.Clone(s.Notes),
		OnDemand: s.OnDemand, OriginalRestore: s.OriginalRestore, DatabaseRecovery: s.DatabaseRecovery, PostgresRecovery: s.PostgresRecovery, MailRecovery: s.MailRecovery, AlertEmail: s.AlertEmail,
		DNSRecovery: s.DNSRecovery, CronRecovery: s.CronRecovery, SSLRecovery: s.SSLRecovery, FTPRecovery: s.FTPRecovery, MySQLUsers: s.MySQLUsers, PostgresUsers: s.PostgresUsers, MailboxRecovery: s.MailboxRecovery, MailboxRestrictions: s.MailboxRestrictions, Plans: slices.Clone(s.Plans)}
	for _, point := range s.Points {
		if _, ok := p.Notes[point.ID]; ok && point.Original != "" {
			if p.Origins == nil {
				p.Origins = map[string]string{}
			}
			p.Origins[point.ID] = point.Original
		}
	}
	for i := range p.Plans {
		p.Plans[i].MonitorSince = time.Time{}
		p.Plans[i].Times = slices.Clone(p.Plans[i].Times)
		for n := range p.Plans[i].Times {
			p.Plans[i].Times[n].Last = ""
		}
	}
	return p
}

func (p savedPolicy) validate(a Account) error {
	if p.MySQLReplace && !p.DatabaseRecovery || p.PostgresReplace && !p.PostgresRecovery {
		return invalid
	}
	if p.MailboxRestrictions && !p.MailboxRecovery {
		return invalid
	}
	if !p.Retention.validLock(p.LockDays) || !p.Monitor.valid() || !p.Format.valid() || len(p.Tags) > 64 || !validLabels(p.Tags) || a.Directory != "" && len(p.Tags) > 0 || !p.QueuePolicy.valid() || !p.Calendar.valid() || !p.Retention.valid() || !validRecipient(p.AlertEmail) {
		return invalid
	}
	if p.Schedule != "" {
		clock, err := time.Parse("15:04", p.Schedule)
		if err != nil || clock.Format("15:04") != p.Schedule {
			return invalid
		}
	}
	if a.Directory != "" && (p.MailRules != (routeFlags{}) || p.OnDemand || p.MySQLUsers || p.PostgresUsers || p.DatabaseRecovery || p.PostgresRecovery || p.MailRecovery || p.OriginalRestore || p.DNSRecovery || p.CronRecovery || p.SSLRecovery || p.MailboxRecovery || p.FTPRecovery || p.ForwardRecovery || p.DomainForwardRecovery) {
		return invalid
	}
	for id, origin := range p.Origins {
		if _, ok := p.Notes[id]; !ok || !digest.MatchString(origin) {
			return invalid
		}
	}
	for id, note := range p.Notes {
		if !digest.MatchString(id) || !note.valid() {
			return invalid
		}
	}
	ids := map[string]bool{}
	for _, plan := range p.Plans {
		if !digest.MatchString(plan.ID) || ids[plan.ID] {
			return invalid
		}
		ids[plan.ID] = true
		for _, tr := range plan.Times {
			if tr.Last != "" {
				return invalid
			}
		}
		// Exercise the same component, filter, schedule and uniqueness
		// validation as the WHM editor without applying any changes.
		if _, err := (State{Plans: p.Plans}).changePlan(Request{Plan: &plan, PlanID: plan.ID}, a.Directory != ""); err != nil {
			return invalid
		}
	}
	return nil
}

func policyFor(a Account) (savedPolicy, error) {
	if a.Held != nil {
		return a.Held.Policy, nil
	}
	dir := filepath.Join(dataDir, a.ID)
	if err := private(dir, true); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return savedPolicy{}, nil
		}
		return savedPolicy{}, err
	}
	file := filepath.Join(dir, "state.json")
	if err := private(file, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return savedPolicy{}, nil
		}
		return savedPolicy{}, err
	}
	f, err := os.Open(file)
	if err != nil {
		return savedPolicy{}, err
	}
	defer f.Close()
	var s State
	if err = readJSON(f, &s); err != nil {
		return savedPolicy{}, errors.New("invalid account state")
	}
	p := portable(s)
	return p, p.validate(a)
}

func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Build a private hard-linked view. No second plaintext copy of a key
// is written, and an atomic replacement of a source file cannot change
// the version already included in this capture.
func (r Repository) backupVault(ctx context.Context) error {
	lock, err := acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	key, err := os.Stat(r.Key)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(configDir, ".vault-view-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	m := vaultManifest{Schema: 1, Created: time.Now().UTC(), Policies: map[string]savedPolicy{}, Files: map[string]string{}}
	err = filepath.WalkDir(configDir, func(src string, entry os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if src == configDir {
			return nil
		}
		name, e := filepath.Rel(configDir, src)
		if e != nil {
			return e
		}
		if entry.IsDir() && strings.HasPrefix(name, ".vault-view-") {
			return filepath.SkipDir
		}
		if name == manifestName {
			return errors.New("reserved vault manifest path already exists")
		}
		if err := private(src, entry.IsDir()); err != nil {
			return err
		}
		target := filepath.Join(stage, name)
		if entry.IsDir() {
			return os.Mkdir(target, 0700)
		}
		if err := os.Link(src, target); err != nil {
			return err
		}
		st, e := os.Lstat(target)
		if e != nil || !st.Mode().IsRegular() || os.SameFile(st, key) {
			return denied
		}
		sum, e := fileDigest(target)
		if e != nil {
			return e
		}
		m.Files[name] = sum
		if single(name) && strings.HasSuffix(name, ".json") {
			a, err := readAccount(stage, strings.TrimSuffix(name, ".json"))
			if err != nil {
				return err
			}
			p, err := policyFor(a)
			if err != nil {
				return fmt.Errorf("cannot back up policy for %s: %w", a.Name, err)
			}
			m.Policies[a.ID] = p
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err = writeJSON(filepath.Join(stage, manifestName), m); err != nil {
		return err
	}
	if _, _, err = readVault(stage); err != nil {
		return err
	}
	return r.store(ctx, stage, "configuration")
}

// Verify the whole restored tree before importing even one account.
// Never accept links, unlisted files or a policy for another repository.
func readVault(dir string) (vaultManifest, []Account, error) {
	var m vaultManifest
	if err := private(dir, true); err != nil {
		return m, nil, err
	}
	path := filepath.Join(dir, manifestName)
	if err := private(path, false); err != nil {
		return m, nil, errors.New("missing or unsafe recovery manifest, use vault recover for manual inspection")
	}
	f, err := os.Open(path)
	if err != nil {
		return m, nil, err
	}
	defer f.Close()
	if err = readJSON(f, &m); err != nil || m.Schema != 1 || m.Created.IsZero() || len(m.Policies) == 0 {
		return m, nil, invalid
	}
	count := 0
	var accounts []Account
	err = filepath.WalkDir(dir, func(src string, entry os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if src == dir || src == path {
			return nil
		}
		if e = private(src, entry.IsDir()); e != nil {
			return e
		}
		if entry.IsDir() {
			return nil
		}
		name, e := filepath.Rel(dir, src)
		if e != nil {
			return e
		}
		sum, e := fileDigest(src)
		if e != nil || m.Files[name] != sum {
			return errors.New("vault file mismatched its manifest")
		}
		count++
		if single(name) && strings.HasSuffix(name, ".json") {
			a, e := readAccount(dir, strings.TrimSuffix(name, ".json"))
			if e != nil {
				return errors.New("invalid account configuration")
			}
			accounts = append(accounts, a)
		}
		return nil
	})
	if err != nil {
		return m, nil, err
	}
	if count != len(m.Files) || len(accounts) != len(m.Policies) {
		return m, nil, invalid
	}
	if _, err = loadFactors(dir); err != nil {
		return m, nil, errors.New("invalid two-factor policy")
	}
	if _, err = loadNotices(dir); err != nil {
		return m, nil, errors.New("invalid privacy notices")
	}
	if _, err = loadResellerPolicy(dir); err != nil {
		return m, nil, errors.New("invalid reseller permissions")
	}
	if _, err = loadActivity(dir); err != nil {
		return m, nil, activityInvalid
	}
	if _, err = loadMonitorDelivery(dir); err != nil {
		return m, nil, errors.New("invalid monitor delivery settings")
	}
	if _, err = loadHooks(dir); err != nil {
		return m, nil, errors.New("invalid automation hooks")
	}
	if _, err = loadConditions(dir); err != nil {
		return m, nil, errors.New("invalid restore conditions")
	}
	if _, err = loadGroups(dir); err != nil {
		return m, nil, errors.New("invalid account group jobs")
	}
	if _, err = profilesAt(dir); err != nil {
		return m, nil, errors.New("invalid destination profiles")
	}
	ids := map[string]bool{}
	for _, a := range accounts {
		p, ok := m.Policies[a.ID]
		if !ok || p.validate(a) != nil {
			return m, nil, invalid
		}
		for _, generation := range a.generations() {
			if _, err = (Repository{Account: generation}).environment(dir); err != nil {
				return m, nil, errors.New("invalid storage environment")
			}
			keys := generation.keyIDs()
			for _, id := range keys {
				name := id + ".key"
				if ids[id] || m.Files[name] == "" {
					return m, nil, errors.New("missing or repeated repository key")
				}
				ids[id] = true
				if st, err := os.Stat(filepath.Join(dir, name)); err != nil || st.Size() < 32 {
					return m, nil, errors.New("invalid repository key")
				}
			}
		}
	}
	return m, accounts, nil
}
