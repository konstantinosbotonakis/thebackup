package recovery

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

	"golang.org/x/sys/unix"
)

var OwnershipChanged = refuse.New(http.StatusConflict, "The recovery review has changed. Refresh and check the current WHM owner, identity and access before activating.")

type Summary struct {
	Origin                                          *account.HistoryOrigin `json:",omitempty"`
	HistoryCount                                    int                    `json:",omitempty"`
	PreviousDomain                                  string                 `json:",omitempty"`
	Missing                                         bool
	Copies                                          []string
	LastCreation                                    *job.Job `json:",omitempty"`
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

func ReviewRecovery(a account.Account) (Summary, account.Account) {
	return reviewRecoveryAt(a, system.ConfigDir)
}

func reviewRecoveryAt(a account.Account, dir string) (Summary, account.Account) {
	report := Summary{Origin: a.Origin, HistoryCount: len(a.History), PreviousDomain: a.Domain, Name: a.Name, Directory: a.Directory != "", PreviousUID: a.UID}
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
		if note.At(now).Pinned {
			report.Protected++
		}
	}
	if a.Directory != "" {
		report.PreviousHome = a.Directory
		report.CurrentHome = a.Directory
		if system.CheckDirectory(a.Directory, a.Repo) != nil {
			return report, a
		}
	} else {
		report.PreviousHome = a.Home
		report.PreviousCreated = a.Created
		current, details, err := account.InspectAccount(a.Name)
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
			a.Origin = &account.HistoryOrigin{UID: a.UID, Created: a.Created, Domain: a.Domain}
		}
		a.Identity = current
		a.Domain = details.Domain
		if a.Reseller != nil {
			who, _, err := account.Identify(details.Owner)
			if err == nil && *a.Reseller == who && !report.IdentityChanged {
				defaults, err := access.LoadResellerPolicy(dir)
				if err != nil {
					return report, a
				}
				report.ResellerRetained = true
				report.ResellerName = who.Name
				for _, key := range account.ResellerKeys {
					if defaults.Allows(a.ResellerRules, key, p.OnDemand) {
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
		Account account.Account
		Review  Summary
	}{a, report})
	fingerprint := sha256.Sum256(data)
	report.Approval = fmt.Sprintf("%x", fingerprint[:12])
	report.Ready = true
	return report, a
}

func useVault(ctx context.Context, r storage.Repository, id string, install bool) error {
	if install {
		daemon, err := system.Acquire("serve.lock")
		if err != nil {
			return errors.New("stop the backup service before importing")
		}
		defer daemon.Close()
		config, err := system.Acquire("enrol.lock")
		if err != nil {
			return err
		}
		defer config.Close()
		if _, err := os.Lstat(SchedulePath); !errors.Is(err, os.ErrNotExist) {
			return errors.New("this server already saves its own settings in a recovery vault. To replace them, remove " + SchedulePath + " first")
		}
		entries, err := os.ReadDir(system.ConfigDir)
		if err != nil || len(entries) != 0 {
			return system.Occupied
		}
	}
	dir, err := r.RestoreTree(ctx, id, "configuration", false)
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(dir))
	m, accounts, err := ReadVault(dir)
	if err != nil {
		return err
	}
	var report []Summary
	for i := range accounts {
		a := &accounts[i]
		a.Held = &account.RecoveryHold{Snapshot: id, Policy: m.Policies[a.ID]}
		// Activity, local staging and recovery journals never cross hosts.
		for n := range a.History {
			a.History[n].Hold.LocalState = ""
			a.History[n].Hold.Snapshot = system.ReviewDigest([]string{"import", id, a.History[n].ID})
		}
		summary, _ := reviewRecoveryAt(*a, dir)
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
		Accounts []Summary
	}{id, m.Created, install, report})
}

// Publish one complete generation with a directory rename. POSIX rejects
// a nonempty destination even if a file appears during the import.
func installVault(dir string, accounts []account.Account) error {
	parent := filepath.Dir(system.ConfigDir)
	stage, err := os.MkdirTemp(parent, ".thebackup-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	// Shared schedules need a fresh membership review on the new host.
	book, err := groups.LoadGroups(dir)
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
			g.Version = system.Token()
		}
		if err = book.Save(stage); err != nil {
			return err
		}
	}
	if err = job.ImportActivity(dir, stage); err != nil {
		return err
	}
	if err = monitor.ImportMonitorDelivery(dir, stage); err != nil {
		return err
	}
	if err = hooks.ImportHooks(dir, stage); err != nil {
		return err
	}
	policy, err := mfa.LoadFactors(dir)
	if err != nil {
		return err
	}
	if policy.Version != "" {
		if err = system.WriteJSON(filepath.Join(stage, mfa.File), policy.Restored()); err != nil {
			return err
		}
	}
	notices, err := access.LoadNotices(dir)
	if err != nil {
		return err
	}
	if notices.Active() {
		// Invalidate acknowledgements from either host, even if a restored
		// user's uid and account creation time happen to be unchanged.
		notices.Revision = system.Token()
		if err = system.WriteJSON(filepath.Join(stage, access.PrivacyFile), notices); err != nil {
			return err
		}
	}
	files := []string{"destinations", storage.File, access.ConditionsFile, access.ResellerFile, storage.SFTPKeyFile, storage.SFTPHostsFile, storage.CredentialsFile}
	for _, a := range accounts {
		if a.Held == nil {
			return refuse.Invalid
		}
		for _, generation := range a.Generations() {
			if _, e := os.Lstat(filepath.Join(system.DataDir, generation.ID)); !errors.Is(e, os.ErrNotExist) {
				return system.Occupied
			}
			files = append(files, generation.EnvFile())
			for _, key := range generation.KeyIDs() {
				files = append(files, key+".key")
			}
		}
		if err = system.WriteJSON(filepath.Join(stage, a.Name+".json"), a); err != nil {
			return err
		}
	}
	for _, name := range files {
		src := filepath.Join(dir, name)
		if _, e := os.Lstat(src); errors.Is(e, os.ErrNotExist) && !strings.HasSuffix(name, ".key") {
			continue
		}
		if err = account.CopyPrivate(src, filepath.Join(stage, name)); err != nil {
			return err
		}
	}
	if err = system.SyncDir(stage); err != nil {
		return err
	}
	if err = unix.Rename(stage, system.ConfigDir); err != nil {
		return fmt.Errorf("cannot install recovered configuration: %w", err)
	}
	return system.SyncDir(parent)
}

func Resume(p account.SavedPolicy, now time.Time, points []storage.Point, snapshot string) job.State {
	// Only future schedules are eligible. Never replay a slot that elapsed
	// during the outage. Expiry requires a separate post-recovery decision.
	s := job.State{Off: p.Off, MailRules: p.MailRules, MySQLReplace: p.MySQLReplace, PostgresReplace: p.PostgresReplace, LockDays: p.LockDays, Monitor: p.Monitor, MonitorSince: plan.MonitorStart(plan.BackupMonitor{}, p.Monitor, time.Time{}, now), Format: p.Format, ForwardRecovery: p.ForwardRecovery, DomainForwardRecovery: p.DomainForwardRecovery, Tags: slices.Clone(p.Tags), QueuePolicy: p.QueuePolicy, Calendar: p.Calendar, Schedule: p.Schedule, Retention: p.Retention, Plans: p.Plans, Notes: remapNotes(p, points),
		OnDemand: p.OnDemand, OriginalRestore: p.OriginalRestore, DatabaseRecovery: p.DatabaseRecovery, PostgresRecovery: p.PostgresRecovery, MailRecovery: p.MailRecovery,
		DNSRecovery: p.DNSRecovery, CronRecovery: p.CronRecovery, SSLRecovery: p.SSLRecovery, FTPRecovery: p.FTPRecovery, MySQLUsers: p.MySQLUsers, PostgresUsers: p.PostgresUsers, MailboxRecovery: p.MailboxRecovery, MailboxRestrictions: p.MailboxRestrictions, AlertEmail: p.AlertEmail, Points: points, Indexed: now, RecoveredFrom: snapshot, ExpiryHold: true}
	s.LastScheduled = s.Calendar.Slot(now, s.Schedule)
	s.Plans = slices.Clone(s.Plans)
	for i := range s.Plans {
		if !s.Plans[i].Disabled {
			s.Plans[i].MonitorSince = plan.MonitorStart(plan.BackupMonitor{}, s.Plans[i].Monitor, time.Time{}, now)
		}
		s.Plans[i].Times = slices.Clone(s.Plans[i].Times)
		for k := range s.Plans[i].Times {
			tr := &s.Plans[i].Times[k]
			tr.Last = tr.Calendar.Slot(now, tr.At)
		}
	}
	return s
}

func activate(ctx context.Context, name, flag, approval string) error {
	daemon, err := system.Acquire("serve.lock")
	if err != nil {
		return errors.New("stop the backup service before activation")
	}
	defer daemon.Close()
	if err = ActivateAccount(ctx, name, flag, approval); err != nil {
		return err
	}
	fmt.Println("Activated", name, "with automatic expiry suspended.")
	return nil
}

func ActivateAccount(ctx context.Context, name, flag, approval string) error {
	config, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer config.Close()
	a, err := account.LoadAccount(name)
	if err != nil {
		return err
	}
	if a.Held == nil {
		return errors.New("account is not on hold")
	}
	report, _ := ReviewRecovery(a)
	required := "--confirm-resume"
	if report.IdentityChanged {
		required = "--confirm-rebind"
	}
	if !report.Ready || approval != report.Approval || flag != required {
		return OwnershipChanged
	}
	if err = system.Private(account.KeyPath(a), false); err != nil {
		return err
	}
	r, err := storage.For(a)
	if err != nil {
		return err
	}
	path := filepath.Join(r.Work, "state.json")
	// An interruption after the state write leaves the configuration held.
	// Only the same unstarted recovery may replace that staged state.
	if err = system.Private(path, false); err == nil {
		data, e := os.ReadFile(path)
		var old job.State
		if e != nil || json.Unmarshal(data, &old) != nil {
			return system.Occupied
		}
		if old.RecoveredFrom != a.Held.Snapshot || !old.ExpiryHold || len(old.Jobs) != 0 {
			if err = preserveAccountState(path, a.Held.Snapshot, a.Held.LocalState); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = r.Run(ctx, r.Work, nil, "check"); err != nil {
		return err
	}
	points, err := r.Snapshots(ctx)
	if err != nil {
		return err
	}
	if len(points) == 0 && (a.Held.Policy.HadPoints || len(a.Held.Policy.Notes) > 0) {
		return errors.New("no usable recovery points in the primary repository")
	}
	after, bound := ReviewRecovery(a)
	if !after.Ready || after.Approval != approval {
		return OwnershipChanged
	}
	s := Resume(a.Held.Policy, time.Now(), points, a.Held.Snapshot)
	if err = system.WriteJSON(path, s); err != nil {
		return err
	}
	// A large catalogue can take time to persist. The account is still
	// held here, so cancellation or a changed owner can safely stop the grant.
	final, _ := ReviewRecovery(a)
	if !final.Ready || final.Approval != approval {
		return OwnershipChanged
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	bound.Held = nil
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, name+".json"), bound); err != nil {
		return err
	}
	return nil
}

func Command(ctx context.Context, args []string) error {
	if len(args) == 4 && args[0] == "rebuild" && args[3] == "--confirm-new-primary" {
		return rebuild(ctx, args[1], args[2])
	}
	if len(args) == 4 && args[0] == "activate" {
		return activate(ctx, args[1], args[2], args[3])
	}
	if len(args) != 1 || args[0] != "status" {
		return refuse.Invalid
	}
	files, err := filepath.Glob(system.ConfigDir + "/*.json")
	if err != nil {
		return err
	}
	report := []Summary{}
	for _, f := range files {
		a, err := account.LoadAccount(strings.TrimSuffix(filepath.Base(f), ".json"))
		if err != nil {
			return err
		}
		if a.Held != nil {
			entry, _ := ReviewRecovery(a)
			report = append(report, entry)
		}
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}
