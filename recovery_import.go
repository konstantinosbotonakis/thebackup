package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var onHold = refuse(http.StatusConflict, "recovered account is on hold")
var ownershipChanged = refuse(http.StatusConflict, "The recovery review has changed. Refresh and check the current WHM owner, identity and access before activating.")
var occupied = errors.New("recovery requires an empty configuration directory and no existing state for the imported accounts")

type recoverySummary struct {
	Origin                                          *historyOrigin `json:",omitempty"`
	HistoryCount                                    int            `json:",omitempty"`
	PreviousDomain                                  string         `json:",omitempty"`
	Missing                                         bool
	Copies                                          []string
	LastCreation                                    *Job     `json:",omitempty"`
	PreviousCreated, CurrentCreated                 string   `json:",omitempty"`
	Rebuilt                                         bool     `json:",omitempty"`
	PreviousHome, CurrentHome, Domain, CurrentOwner string   `json:",omitempty"`
	Access                                          []string `json:",omitempty"`
	Name                                            string
	Directory                                       bool
	Plans, Schedules, Protected                     int
	ExpiryConfigured                                bool
	PreviousUID, CurrentUID                         uint32
	Ready, IdentityChanged, ResellerRetained        bool
	ResellerName                                    string   `json:",omitempty"`
	ResellerRights                                  []string `json:",omitempty"`
	Approval                                        string   `json:",omitempty"`
}

func (a Account) reviewRecovery() (recoverySummary, Account) {
	return a.reviewRecoveryAt(configDir)
}

func (a Account) reviewRecoveryAt(dir string) (recoverySummary, Account) {
	report := recoverySummary{Origin: a.Origin, HistoryCount: len(a.History), PreviousDomain: a.Domain, Name: a.Name, Directory: a.Directory != "", PreviousUID: a.UID}
	if a.Held == nil {
		return report, a
	}
	report.Rebuilt = a.Held.Rebuilt
	p := a.Held.Policy
	if p.OnDemand {
		report.Access = append(report.Access, "On-demand backup")
	}
	if p.OriginalRestore {
		report.Access = append(report.Access, "Original file locations")
	}
	if p.MySQLUsers {
		report.Access = append(report.Access, "MySQL / MariaDB users")
	}
	if p.PostgresUsers {
		report.Access = append(report.Access, "PostgreSQL users")
	}
	if p.MySQLReplace {
		report.Access = append(report.Access, "Replace MySQL / MariaDB databases")
	}
	if p.PostgresReplace {
		report.Access = append(report.Access, "Replace PostgreSQL databases")
	}
	if p.DatabaseRecovery {
		report.Access = append(report.Access, "MySQL / MariaDB")
	}
	if p.PostgresRecovery {
		report.Access = append(report.Access, "PostgreSQL")
	}
	if p.DNSRecovery {
		report.Access = append(report.Access, "DNS")
	}
	if p.CronRecovery {
		report.Access = append(report.Access, "Cron jobs")
	}
	if p.SSLRecovery {
		report.Access = append(report.Access, "SSL certificates")
	}
	if p.FTPRecovery {
		report.Access = append(report.Access, "FTP accounts")
	}
	if p.MailRules.Defaults {
		report.Access = append(report.Access, "Default addresses")
	}
	if p.MailRules.Global {
		report.Access = append(report.Access, "Global email filters")
	}
	if p.MailRules.Mailbox {
		report.Access = append(report.Access, "Mailbox filters")
	}
	if p.ForwardRecovery {
		report.Access = append(report.Access, "Address forwarders")
	}
	if p.DomainForwardRecovery {
		report.Access = append(report.Access, "Domain forwarders")
	}
	if p.MailboxRecovery {
		report.Access = append(report.Access, "Mailbox settings")
	}
	if p.MailboxRestrictions {
		report.Access = append(report.Access, "Mailbox restrictions")
	}
	if p.MailRecovery {
		report.Access = append(report.Access, "Mailboxes")
	}
	report.Plans = len(p.Plans)
	report.ExpiryConfigured = p.Retention.Last > 0
	if p.Schedule != "" {
		report.Schedules++
	}
	for _, plan := range p.Plans {
		if !plan.Disabled {
			report.Schedules += len(plan.Times)
		}
		if plan.Retention.Last > 0 {
			report.ExpiryConfigured = true
		}
	}
	now := time.Now()
	for _, note := range p.Notes {
		if note.at(now).Pinned {
			report.Protected++
		}
	}
	if a.Directory != "" {
		report.PreviousHome = a.Directory
		report.CurrentHome = a.Directory
		if checkDirectory(a.Directory, a.Repo) != nil {
			return report, a
		}
	} else {
		report.PreviousHome = a.Home
		report.PreviousCreated = a.Created
		current, details, err := inspectAccount(a.Name)
		if err != nil {
			return report, a
		}
		report.CurrentUID = current.UID
		report.CurrentHome = current.Home
		report.CurrentCreated = current.Created
		report.Domain = details.Domain
		report.CurrentOwner = details.Owner
		report.IdentityChanged = current != a.Identity
		if report.IdentityChanged && a.Origin == nil {
			a.Origin = &historyOrigin{a.UID, a.Created, a.Domain}
		}
		a.Identity = current
		a.Domain = details.Domain
		if a.Reseller != nil {
			who, _, err := identify(details.Owner)
			if err == nil && *a.Reseller == who && !report.IdentityChanged {
				defaults, err := loadResellerPolicy(dir)
				if err != nil {
					return report, a
				}
				report.ResellerRetained = true
				report.ResellerName = who.Name
				for _, key := range resellerKeys {
					if defaults.allows(a.ResellerRules, key, p.OnDemand) {
						report.ResellerRights = append(report.ResellerRights, key)
					}
				}
			} else {
				a.Reseller = nil
				a.ResellerRules = nil
				a.ResellerVersion = ""
			}
		}
	}
	// This is a public review identifier, not a credential. Bind the approval
	// to the current identity and exact policy, including any dropped grant.
	data, _ := json.Marshal(struct {
		Account Account
		Review  recoverySummary
	}{a, report})
	fingerprint := sha256.Sum256(data)
	report.Approval = fmt.Sprintf("%x", fingerprint[:12])
	report.Ready = true
	return report, a
}

func (r Repository) useVault(ctx context.Context, id string, install bool) error {
	if install {
		daemon, err := acquire("serve.lock")
		if err != nil {
			return errors.New("stop the backup service before importing")
		}
		defer daemon.Close()
		config, err := acquire("enrol.lock")
		if err != nil {
			return err
		}
		defer config.Close()
		if _, err := os.Lstat(schedulePath); !errors.Is(err, os.ErrNotExist) {
			return occupied
		}
		entries, err := os.ReadDir(configDir)
		if err != nil || len(entries) != 0 {
			return occupied
		}
	}
	dir, err := r.restoreTree(ctx, id, "configuration", false)
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(dir))
	m, accounts, err := readVault(dir)
	if err != nil {
		return err
	}
	var report []recoverySummary
	for i := range accounts {
		a := &accounts[i]
		a.Held = &recoveryHold{Snapshot: id, Policy: m.Policies[a.ID]}
		// Activity, local staging and recovery journals never cross hosts.
		for n := range a.History {
			a.History[n].Hold.LocalState = ""
			a.History[n].Hold.Snapshot = reviewDigest([]string{"import", id, a.History[n].ID})
		}
		summary, _ := a.reviewRecoveryAt(dir)
		report = append(report, summary)
	}
	if install {
		if err = installVault(dir, accounts); err != nil {
			return err
		}
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Snapshot string
		Created  time.Time
		Imported bool
		Accounts []recoverySummary
	}{id, m.Created, install, report})
}

func copyPrivate(from, to string) error {
	if err := private(from, false); err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := io.Copy(out, in)
	return errors.Join(writeErr, out.Sync(), out.Close())
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Publish one complete generation with a directory rename. POSIX rejects
// a nonempty destination even if a file appears during the import.
func installVault(dir string, accounts []Account) error {
	parent := filepath.Dir(configDir)
	stage, err := os.MkdirTemp(parent, ".thebackup-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	// Shared schedules need a fresh membership review on the new host.
	book, err := loadGroups(dir)
	if err != nil {
		return err
	}
	if len(book.Jobs) > 0 || len(book.Filters) > 0 {
		for i := range book.Jobs {
			g := &book.Jobs[i]
			g.Plan.Disabled = true
			g.Plan.MonitorSince = time.Time{}
			for n := range g.Plan.Times {
				g.Plan.Times[n].Last = ""
			}
			g.Report = nil
			g.Version = token()
		}
		if err = book.write(stage); err != nil {
			return err
		}
	}
	if err = importActivity(dir, stage); err != nil {
		return err
	}
	if err = importMonitorDelivery(dir, stage); err != nil {
		return err
	}
	if err = importHooks(dir, stage); err != nil {
		return err
	}
	policy, err := loadFactors(dir)
	if err != nil {
		return err
	}
	if policy.Version != "" {
		if err = writeJSON(filepath.Join(stage, factorFile), policy.restored()); err != nil {
			return err
		}
	}
	notices, err := loadNotices(dir)
	if err != nil {
		return err
	}
	if notices.active() {
		// Invalidate acknowledgements from either host, even if a restored
		// user's uid and account creation time happen to be unchanged.
		notices.Revision = token()
		if err = writeJSON(filepath.Join(stage, privacyFile), notices); err != nil {
			return err
		}
	}
	files := []string{"destinations", storageFile, conditionsFile, resellerFile, sftpKeyFile, sftpHostsFile, credentialsFile}
	for _, a := range accounts {
		if a.Held == nil {
			return invalid
		}
		for _, generation := range a.generations() {
			if _, e := os.Lstat(filepath.Join(dataDir, generation.ID)); !errors.Is(e, os.ErrNotExist) {
				return occupied
			}
			files = append(files, generation.envFile())
			for _, key := range generation.keyIDs() {
				files = append(files, key+".key")
			}
		}
		if err = writeJSON(filepath.Join(stage, a.Name+".json"), a); err != nil {
			return err
		}
	}
	for _, name := range files {
		src := filepath.Join(dir, name)
		if _, e := os.Lstat(src); errors.Is(e, os.ErrNotExist) && !strings.HasSuffix(name, ".key") {
			continue
		}
		if err = copyPrivate(src, filepath.Join(stage, name)); err != nil {
			return err
		}
	}
	if err = syncDir(stage); err != nil {
		return err
	}
	if err = unix.Rename(stage, configDir); err != nil {
		return fmt.Errorf("cannot install recovered configuration: %w", err)
	}
	return syncDir(parent)
}

func (p savedPolicy) resume(now time.Time, points []Point, snapshot string) State {
	// Only future schedules are eligible. Never replay a slot that elapsed
	// during the outage. Expiry requires a separate post-recovery decision.
	s := State{Off: p.Off, MailRules: p.MailRules, MySQLReplace: p.MySQLReplace, PostgresReplace: p.PostgresReplace, LockDays: p.LockDays, Monitor: p.Monitor, MonitorSince: monitorStart(backupMonitor{}, p.Monitor, time.Time{}, now), Format: p.Format, ForwardRecovery: p.ForwardRecovery, DomainForwardRecovery: p.DomainForwardRecovery, Tags: slices.Clone(p.Tags), QueuePolicy: p.QueuePolicy, Calendar: p.Calendar, Schedule: p.Schedule, Retention: p.Retention, Plans: p.Plans, Notes: p.remapNotes(points),
		OnDemand: p.OnDemand, OriginalRestore: p.OriginalRestore, DatabaseRecovery: p.DatabaseRecovery, PostgresRecovery: p.PostgresRecovery, MailRecovery: p.MailRecovery,
		DNSRecovery: p.DNSRecovery, CronRecovery: p.CronRecovery, SSLRecovery: p.SSLRecovery, FTPRecovery: p.FTPRecovery, MySQLUsers: p.MySQLUsers, PostgresUsers: p.PostgresUsers, MailboxRecovery: p.MailboxRecovery, MailboxRestrictions: p.MailboxRestrictions, AlertEmail: p.AlertEmail, Points: points, Indexed: now, RecoveredFrom: snapshot, ExpiryHold: true}
	s.LastScheduled = s.Calendar.slot(now, s.Schedule)
	s.Plans = slices.Clone(s.Plans)
	for i := range s.Plans {
		if !s.Plans[i].Disabled {
			s.Plans[i].MonitorSince = monitorStart(backupMonitor{}, s.Plans[i].Monitor, time.Time{}, now)
		}
		s.Plans[i].Times = slices.Clone(s.Plans[i].Times)
		for k := range s.Plans[i].Times {
			tr := &s.Plans[i].Times[k]
			tr.Last = tr.Calendar.slot(now, tr.At)
		}
	}
	return s
}

func activate(ctx context.Context, name, flag, approval string) error {
	daemon, err := acquire("serve.lock")
	if err != nil {
		return errors.New("stop the backup service before activation")
	}
	defer daemon.Close()
	if err = activateAccount(ctx, name, flag, approval); err != nil {
		return err
	}
	fmt.Println("Activated", name, "with automatic expiry suspended.")
	return nil
}

func activateAccount(ctx context.Context, name, flag, approval string) error {
	config, err := acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer config.Close()
	a, err := loadAccount(name)
	if err != nil {
		return err
	}
	if a.Held == nil {
		return errors.New("account is not on hold")
	}
	report, _ := a.reviewRecovery()
	required := "--confirm-resume"
	if report.IdentityChanged {
		required = "--confirm-rebind"
	}
	if !report.Ready || approval != report.Approval || flag != required {
		return ownershipChanged
	}
	if err = private(keyPath(a), false); err != nil {
		return err
	}
	r, err := repository(a)
	if err != nil {
		return err
	}
	path := filepath.Join(r.Work, "state.json")
	// An interruption after the state write leaves the configuration held.
	// Only the same unstarted recovery may replace that staged state.
	if err = private(path, false); err == nil {
		data, e := os.ReadFile(path)
		var old State
		if e != nil || json.Unmarshal(data, &old) != nil {
			return occupied
		}
		if old.RecoveredFrom != a.Held.Snapshot || !old.ExpiryHold || len(old.Jobs) != 0 {
			if err = preserveAccountState(path, a.Held.Snapshot, a.Held.LocalState); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = r.run(ctx, r.Work, nil, "check"); err != nil {
		return err
	}
	points, err := r.snapshots(ctx)
	if err != nil {
		return err
	}
	if len(points) == 0 && (a.Held.Policy.HadPoints || len(a.Held.Policy.Notes) > 0) {
		return errors.New("no usable recovery points in the primary repository")
	}
	after, bound := a.reviewRecovery()
	if !after.Ready || after.Approval != approval {
		return ownershipChanged
	}
	s := a.Held.Policy.resume(time.Now(), points, a.Held.Snapshot)
	if err = writeJSON(path, s); err != nil {
		return err
	}
	// A large catalogue can take time to persist. The account is still
	// held here, so cancellation or a changed owner can safely stop the grant.
	final, _ := a.reviewRecovery()
	if !final.Ready || final.Approval != approval {
		return ownershipChanged
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	bound.Held = nil
	if err = writeJSON(filepath.Join(configDir, name+".json"), bound); err != nil {
		return err
	}
	return nil
}

func recoveryCommand(ctx context.Context, args []string) error {
	if len(args) == 4 && args[0] == "rebuild" && args[3] == "--confirm-new-primary" {
		return rebuild(ctx, args[1], args[2])
	}
	if len(args) == 4 && args[0] == "activate" {
		return activate(ctx, args[1], args[2], args[3])
	}
	if len(args) != 1 || args[0] != "status" {
		return invalid
	}
	files, err := filepath.Glob(configDir + "/*.json")
	if err != nil {
		return err
	}
	report := []recoverySummary{}
	for _, f := range files {
		a, err := loadAccount(strings.TrimSuffix(filepath.Base(f), ".json"))
		if err != nil {
			return err
		}
		if a.Held != nil {
			entry, _ := a.reviewRecovery()
			report = append(report, entry)
		}
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}
