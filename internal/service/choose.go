package service

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Every cPanel account is off until the administrator switches it on. Off
// stops new backups and keeps the existing ones.
var accountOff = refuse.New(http.StatusBadRequest, "Backups are off for this account. Switch them on first.")
var accountOn = refuse.New(http.StatusConflict, "Backups are already on for this account. Refresh the list.")

const newAccountsPath = system.DataDir + "/new-accounts.json"

type accountChoice struct {
	Name, Domain string
	Issue        string `json:",omitempty"` // Why it cannot change here.
	Bytes        int64  `json:",omitempty"`
	Count        int    `json:",omitempty"`
	On           bool   `json:",omitempty"`
	Known        bool   `json:",omitempty"` // Has settings of its own.
	Problem      string `json:",omitempty"`
}
type choiceView struct {
	Accounts []accountChoice
	New      *backupStart `json:",omitempty"`
}

// backupStart is how an account begins. The same values can apply to
// accounts created after Since.
type backupStart struct {
	Since                 time.Time
	Destination, Approval string
	Encrypted             bool `json:",omitempty"`
	Schedule              string
	Calendar              plan.Calendar
	Retention             plan.Retention
}
type newAccountStore struct {
	wake     chan struct{}
	mu       sync.Mutex
	rule     *backupStart
	problems map[string]string
}

type startInput struct {
	Destination, Approval, Schedule string
	Encrypted                       bool
	Calendar                        plan.Calendar
	Retention                       plan.Retention
}

func (q startInput) start() (backupStart, error) {
	b := backupStart{Destination: q.Destination, Approval: q.Approval, Encrypted: q.Encrypted, Schedule: q.Schedule, Calendar: q.Calendar, Retention: q.Retention}
	return b, b.validate()
}

func (b backupStart) validate() error {
	if b.Schedule != "" {
		if clock, err := time.Parse("15:04", b.Schedule); err != nil || clock.Format("15:04") != b.Schedule {
			return refuse.Invalid
		}
	}
	if !b.Calendar.Valid() || !b.Retention.Valid() {
		return refuse.Invalid
	}
	return nil
}

func (n *newAccountStore) open() error {
	if err := system.Private(newAccountsPath, false); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	f, err := os.Open(newAccountsPath)
	if err != nil {
		return err
	}
	defer f.Close()
	var rule backupStart
	if err = system.ReadJSON(f, &rule); err != nil {
		return err
	}
	n.rule = &rule
	return rule.validate()
}

func (s *Service) showChoices(ctx context.Context, _ *call, _ noInput) (Result, error) {
	profiles, err := profileApprovals()
	if err != nil {
		return Result{}, err
	}
	choices, err := s.accountChoices(ctx)
	return Result{GroupProfiles: profiles, Choices: choices}, err
}

// profileApprovals name the storage places. The digest changes with the
// address, so nobody chooses a place that has moved since.
func profileApprovals() (map[string]string, error) {
	dests, err := storage.Profiles()
	if err != nil {
		return nil, err
	}
	approvals := make(map[string]string, len(dests))
	for label, path := range dests {
		approvals[label] = system.ReviewDigest([]string{label, path})
	}
	return approvals, nil
}

func (s *Service) switchAccountOn(ctx context.Context, c *call, in startInput) (Result, error) {
	start, err := in.start()
	if err != nil {
		return Result{}, err
	}
	return Result{}, s.switchOn(ctx, c.account, start)
}

func (s *Service) switchAccountOff(_ context.Context, c *call, _ noInput) (Result, error) {
	t := s.registry()[c.account]
	if t == nil {
		return Result{}, refuse.Missing
	}
	if err := t.switchOff(time.Now()); err != nil {
		return Result{}, err
	}
	s.newAccounts.signal()
	return Result{}, nil
}

func (s *Service) newAccountsOn(_ context.Context, _ *call, in startInput) (Result, error) {
	start, err := in.start()
	if err != nil {
		return Result{}, err
	}
	profiles, err := profileApprovals()
	if err != nil {
		return Result{}, err
	}
	if approval, ok := profiles[start.Destination]; !ok || start.Approval != approval {
		return Result{}, refuse.StorageChanged
	}
	n := &s.newAccounts
	n.mu.Lock()
	defer n.mu.Unlock()
	start.Since = time.Now().UTC()
	if n.rule != nil {
		start.Since = n.rule.Since
	}
	if err = system.WriteJSON(newAccountsPath, start); err != nil {
		return Result{}, err
	}
	n.rule = &start
	return Result{}, nil
}

func (s *Service) newAccountsOff(context.Context, *call, noInput) (Result, error) {
	n := &s.newAccounts
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := os.Remove(newAccountsPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	n.rule, n.problems = nil, nil
	return Result{}, nil
}

func (s *Service) accountChoices(ctx context.Context) (*choiceView, error) {
	tenants := s.registry()
	names, err := groupNames(tenants, true)
	if err != nil {
		return nil, err
	}
	sizes, err := diskUsage(ctx)
	if err != nil {
		log.Printf("account sizes are unavailable: %v", err)
	}
	n := &s.newAccounts
	n.mu.Lock()
	defer n.mu.Unlock()
	v := &choiceView{Accounts: []accountChoice{}, New: n.rule}
	for _, name := range names {
		who, details, err := account.Metadata(name)
		c := accountChoice{Name: name, Domain: details.Domain, Bytes: sizes[name], Problem: n.problems[name]}
		if t := tenants[name]; t != nil {
			if t.repo.Directory != "" {
				continue
			}
			state := t.view()
			c.Known, c.On, c.Count = true, !state.Off, len(state.Points)
			if t.repo.Held != nil || err != nil || who != t.repo.Identity {
				c.Issue = "Needs a review first. Open the account."
			} else if state.Off && details.Suspended {
				c.Issue = "Suspended in WHM. Unsuspend it first."
			}
		} else if err != nil {
			continue
		} else if details.Suspended {
			c.Issue = "Suspended in WHM. Unsuspend it first."
		}
		v.Accounts = append(v.Accounts, c)
	}
	return v, nil
}

// WHM reports every account at once, including databases and mail.
func diskUsage(ctx context.Context) (map[string]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/bin/whmapi1", "--output=json", "get_disk_usage")
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	system.Isolate(cmd)
	var out system.Bounded
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return readUsage(out.Bytes())
}

func readUsage(data []byte) (map[string]int64, error) {
	var reply struct {
		Metadata struct {
			Result int
			Reason string
		}
		Data struct {
			Accounts []struct {
				User   string
				Blocks json.RawMessage `json:"blocks_used"`
			}
		}
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return nil, err
	}
	if reply.Metadata.Result != 1 {
		return nil, errors.New(reply.Metadata.Reason)
	}
	sizes := make(map[string]int64, len(reply.Data.Accounts))
	for _, a := range reply.Data.Accounts {
		// WHM sends a number or a string. Leave out anything else.
		if blocks, err := strconv.ParseInt(strings.Trim(string(a.Blocks), `"`), 10, 64); err == nil && blocks > 0 && blocks < 1<<50 {
			sizes[a.User] = blocks << 10
		}
	}
	return sizes, nil
}

func (s *Service) switchOn(ctx context.Context, name string, start backupStart) error {
	renamed := s.takeOver(name)
	if t := s.registry()[name]; t != nil {
		if err := t.start(start, time.Now()); renamed && errors.Is(err, accountOn) {
			return accountRenamed // It goes on with its own schedule.
		} else if err != nil {
			return err
		}
	} else {
		first := job.State{Retention: start.Retention}
		allowCustomer(&first)
		if err := start.begin(&first, time.Now()); err != nil {
			return err
		}
		for {
			err := s.provision(ctx, name, enrolment{Destination: start.Destination, Encrypted: start.Encrypted, Approval: start.Approval}, first)
			if err == nil {
				break
			}
			if !errors.Is(err, refuse.Busy) || s.registry()[name] != nil || !system.Pause(ctx) {
				return err
			}
		}
	}
	s.signal()
	s.newAccounts.signal()
	return nil
}

func (n *newAccountStore) signal() {
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// begin sets the schedule and queues a backup at once.
func (b backupStart) begin(s *job.State, now time.Time) error {
	s.Off = false
	s.Schedule, s.Calendar = b.Schedule, b.Calendar
	// Today's time may have passed already. This backup covers it.
	s.LastScheduled = max(s.LastScheduled, s.Calendar.Slot(now, s.Schedule))
	j := job.Job{ID: system.Token(), Action: "backup", Created: now, State: "Queued"}
	configure(&j, s.QueuePolicy, plan.BackupPlan{Monitor: s.Monitor})
	return enqueue(s, j, true)
}

// start switches an account on again. It keeps its own retention, so this never
// removes an older backup.
func (t *Tenant) start(b backupStart, now time.Time) error {
	if err := t.refuseSuspended(); err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.repo.Held != nil || t.repo.Directory != "" {
		return account.OnHold
	}
	if t.retired || t.switching || t.managing {
		return refuse.Busy
	}
	s := t.state
	if !s.Off {
		return accountOn
	}
	if err := b.begin(&s, now); err != nil {
		return err
	}
	if err := t.save(s); err != nil {
		return err
	}
	// Its last backup can be old. The alarm for that counts from here, or it
	// would come before the first new backup.
	t.suspension.resumed = now
	return nil
}

func (t *Tenant) switchOff(now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.repo.Held != nil || t.repo.Directory != "" {
		return account.OnHold
	}
	if t.retired || t.switching || t.managing {
		return refuse.Busy
	}
	s := t.state
	s.Off = true
	s.Jobs = slices.Clone(s.Jobs)
	running := false
	for i := range s.Jobs {
		j := &s.Jobs[i]
		if !j.Capture() {
			continue
		}
		if j.Pending() {
			j.State, j.Finished, j.Paused, j.RetryAt = "Cancelled", now, false, time.Time{}
		}
		running = running || j.State == "Running"
	}
	if err := t.save(s); err != nil {
		return err
	}
	if running && t.cancel != nil {
		t.cancel()
	}
	return nil
}

// newAccountLoop switches on accounts that cPanel created after the
// administrator asked for it. Older ones stay as they are. The icons follow.
func (s *Service) newAccountLoop(ctx context.Context) {
	tick := time.NewTicker(5 * time.Minute)
	defer tick.Stop()
	for {
		s.addNewAccounts(ctx)
		s.updateIcons(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.newAccounts.wake:
		case <-tick.C:
		}
	}
}

func (n *newAccountStore) replaced(rule *backupStart) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.rule != rule
}

func (s *Service) addNewAccounts(ctx context.Context) {
	n := &s.newAccounts
	n.mu.Lock()
	rule := n.rule
	n.mu.Unlock()
	if rule == nil {
		return
	}
	tenants := s.registry()
	names, err := groupNames(tenants, true)
	if err != nil {
		log.Printf("cannot look for new accounts: %v", err)
		return
	}
	problems := map[string]string{}
	for _, name := range names {
		if tenants[name] != nil {
			continue
		}
		who, _, err := account.InspectAccount(name)
		if err != nil {
			continue
		}
		created, err := strconv.ParseInt(who.Created, 10, 64)
		if err != nil || created < rule.Since.Unix() {
			continue
		}
		// Each account takes a while. The administrator may have taken the rule
		// back or changed it since the last one.
		if n.replaced(rule) {
			n.signal()
			return
		}
		if err = s.switchOn(ctx, name, *rule); ctx.Err() != nil {
			return
		} else if err != nil && !errors.Is(err, accountRenamed) {
			log.Printf("cannot switch on backups for the new account %s: %v", name, err)
			problems[name] = err.Error()
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.rule == rule {
		n.problems = problems
	}
}
