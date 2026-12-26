package service

import (
	"bufio"
	"context"
	"errors"
	"log"
	"maps"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/monitor"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// Backups of an account that cPanel no longer has stay until the administrator
// sets a rule. Even then nothing goes without an email and a week to react.
const (
	deletedPath   = system.DataDir + "/deleted-accounts.json"
	retiredDir    = system.DataDir + "/retired"
	deletedNotice = 7 // Days between the email and the removal.
)

var deletedChanged = refuse.New(http.StatusConflict, "The list of deleted accounts changed. Open it again.")
var deletedPaused = refuse.New(http.StatusBadRequest, "Automatic deletion is paused for this account. Open it to allow deletion again.")
var deletedNoMail = refuse.New(http.StatusBadRequest, "Enter an email address for the warnings.")
var deletedRenamed = refuse.New(http.StatusConflict, "This account has another name in cPanel now, so its backups stay. To remove them anyway, open its histories and choose Retention.")
var deletedUnavailable = refuse.New(http.StatusConflict, "The rule for deleted accounts is unreadable, so nothing is deleted. Check the service log.")

type deletedMode string

const (
	keepDeleted   deletedMode = ""       // Backups stay.
	askDeleted    deletedMode = "ask"    // One email, then the administrator decides.
	expireDeleted deletedMode = "expire" // Backups go after Days.
)

type deletedRule struct {
	Mode  deletedMode
	Days  int    `json:",omitempty"`
	Email string `json:",omitempty"`
}
type deletedAccount struct {
	ID     string
	Since  time.Time // First seen missing.
	Warned time.Time `json:",omitzero"`
	Keep   bool      `json:",omitempty"`
}
type deletedBook struct {
	deletedRule
	Accounts map[string]deletedAccount
}
type deletedFailure struct {
	at   time.Time
	text string
}
type deletedStore struct {
	wake        chan struct{}
	mu          sync.Mutex
	file        string
	book        deletedBook
	failed      map[string]deletedFailure // Removals that could not start.
	mailFailed  bool
	unavailable bool
}
type deletedItem struct {
	Name, Domain, ID string
	Since            time.Time
	Due, Warned      time.Time `json:",omitzero"`
	Keep             bool      `json:",omitempty"`
	Removing         bool      `json:",omitempty"`
	Protected        bool      `json:",omitempty"` // Only protected backups are left.
	Count            int
	Bytes            int64  `json:",omitempty"`
	Blocked          string `json:",omitempty"` // Why no rule can remove them now.
	Issue            string `json:",omitempty"` // What needs attention under the present rule.
}
type deletedView struct {
	deletedRule
	Revision   string
	Suggested  string `json:",omitempty"`
	MailFailed bool   `json:",omitempty"`
	Accounts   []deletedItem
}

func (r deletedRule) validate() error {
	switch r.Mode {
	case keepDeleted:
		if r.Days != 0 || r.Email != "" {
			return refuse.Invalid
		}
		return nil
	case askDeleted:
		if r.Days != 0 {
			return refuse.Invalid
		}
	case expireDeleted:
		if r.Days < deletedNotice || r.Days > 3650 {
			return refuse.Invalid
		}
	default:
		return refuse.Invalid
	}
	if r.Email == "" || !plan.ValidRecipient(r.Email) {
		return deletedNoMail
	}
	return nil
}

// due is when the backups go, or zero while nothing removes them. Before the
// email is out, the week counts from now.
func (r deletedRule) due(a deletedAccount, now time.Time) time.Time {
	if r.Mode != expireDeleted || a.Keep {
		return time.Time{}
	}
	due, notice := a.Since.AddDate(0, 0, r.Days), a.Warned
	if notice.IsZero() {
		notice = now
	}
	if notice = notice.AddDate(0, 0, deletedNotice); notice.After(due) {
		return notice
	}
	return due
}

func (r deletedRule) warns(a deletedAccount, now time.Time) bool {
	if a.Keep || !a.Warned.IsZero() {
		return false
	}
	return r.Mode == askDeleted || r.Mode == expireDeleted && !r.due(a, now).After(now.AddDate(0, 0, deletedNotice))
}

func (r deletedRule) expired(a deletedAccount, now time.Time) bool {
	due := r.due(a, now)
	return !due.IsZero() && !a.Warned.IsZero() && !now.Before(due)
}

// The rule belongs to this server. A recovery vault does not carry it.
func (d *deletedStore) open(file string) error {
	d.file = file
	var saved deletedBook
	err := system.ReadPrivateJSON(file, &saved)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = saved.validate()
	}
	for name, a := range saved.Accounts {
		if !system.Username.MatchString(name) || !system.Digest.MatchString(a.ID) || a.Since.IsZero() {
			err = refuse.Invalid
		}
	}
	// Nothing goes by a rule that was only read in part.
	if err == nil {
		d.book = saved
	}
	return err
}

func (d *deletedStore) signal() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// change writes the new book before anyone can act on it.
func (d *deletedStore) change(edit func(*deletedBook) error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unavailable {
		return deletedUnavailable
	}
	next := d.book
	if next.Accounts = maps.Clone(d.book.Accounts); next.Accounts == nil {
		next.Accounts = map[string]deletedAccount{}
	}
	if err := edit(&next); err != nil {
		return err
	}
	if next.deletedRule == d.book.deletedRule && maps.Equal(next.Accounts, d.book.Accounts) {
		return nil
	}
	if err := system.WriteJSON(d.file, next); err != nil {
		return err
	}
	d.book = next
	return nil
}

// writable saves the book as it is, which fails on a full disk.
func (d *deletedStore) writable() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return system.WriteJSON(d.file, d.book)
}

func (d *deletedStore) snapshot() deletedBook {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.book
}

// follow starts the clock of accounts that disappeared and forgets the ones
// that came back or continue with another history.
func (b *deletedBook) follow(missing map[string]string, now time.Time) {
	maps.DeleteFunc(b.Accounts, func(name string, a deletedAccount) bool { return missing[name] != a.ID })
	for name, id := range missing {
		if _, known := b.Accounts[name]; !known {
			b.Accounts[name] = deletedAccount{ID: id, Since: now}
		}
	}
}

// renamed tells whether the account goes on under another name. cPanel keeps
// the user number and the creation time when it renames one, and no other
// account has both.
func renamed(a account.Account) bool {
	u, err := user.LookupId(strconv.FormatUint(uint64(a.UID), 10))
	if err != nil || u.Username == a.Name {
		return false
	}
	who, _, err := account.Metadata(u.Username)
	return err == nil && who.UID == a.UID && who.Created == a.Created
}

// deletedIssue explains why the backups of a deleted account have to stay.
func (t *Tenant) deletedIssue() error {
	if t.repo.Held != nil {
		return account.OnHold
	}
	if t.view().ExpiryHold {
		return deletedPaused
	}
	if renamed(t.repo.Account) {
		return deletedRenamed
	}
	return t.repo.Vacant()
}

func (s *Service) deletedView(now time.Time) (*deletedView, error) {
	rules, err := s.orphans.snapshot()
	if err != nil {
		return nil, err
	}
	d := &s.deleted
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unavailable {
		return nil, deletedUnavailable
	}
	v := &deletedView{deletedRule: d.book.deletedRule, Accounts: []deletedItem{}, MailFailed: d.mailFailed, Suggested: s.monitors.address()}
	if v.Suggested == "" {
		v.Suggested = contactAddress("/etc/wwwacct.conf")
	}
	tenants := s.registry()
	ids := []string{}
	for _, name := range slices.Sorted(maps.Keys(tenants)) {
		t := tenants[name]
		if !t.repo.MissingAccount() {
			continue
		}
		a := d.book.Accounts[name]
		if a.ID != t.repo.ID {
			a = deletedAccount{ID: t.repo.ID, Since: now}
		}
		// Saving the list also saves who is kept, so that belongs to the review.
		ids = append(ids, a.ID+" "+strconv.FormatBool(a.Keep))
		points := t.view().Points
		item := deletedItem{Name: name, Domain: t.repo.Domain, ID: a.ID, Since: a.Since, Warned: a.Warned, Keep: a.Keep, Count: len(points)}
		if len(points) > 0 {
			item.Bytes = points[0].Bytes
		}
		rule := rules[a.ID].removal(a.Since)
		issue := t.deletedIssue()
		if issue != nil {
			item.Blocked = issue.Error()
		}
		// What keeps a rule from removing backups only matters while one wants to.
		wanted := d.book.Mode == expireDeleted && !a.Keep
		switch {
		case rule.State == "Running" || rule.State == "Scheduled" && !rule.Next.After(now):
			item.Removing = true
		case issue != nil:
			if wanted {
				item.Issue = item.Blocked
			}
		default:
			item.Protected = rule.Kept > 0 && rule.State == "Complete"
			// Nothing has gone yet when a removal is blocked.
			if rule.State != "Blocked" || !a.Keep {
				item.Issue = rule.Problem
			}
			if item.Issue == "" && wanted {
				item.Issue = d.failed[name].text
			}
			// After a complete removal only protected backups are left, or
			// those of an earlier account with this name.
			if rule.State != "Complete" {
				item.Due = d.book.due(a, now)
			}
		}
		v.Accounts = append(v.Accounts, item)
	}
	v.Revision = system.ReviewDigest([]any{v.deletedRule, ids})
	return v, nil
}

// contactAddress is the first address that WHM writes to.
func contactAddress(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	for lines := bufio.NewScanner(f); lines.Scan(); {
		if value, ok := strings.CutPrefix(lines.Text(), "CONTACTEMAIL"); ok {
			for _, address := range strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune(" \t,;", r) }) {
				if plan.ValidRecipient(address) {
					return address
				}
			}
		}
	}
	return ""
}

func (s *Service) showDeleted(context.Context, *call, noInput) (Result, error) {
	v, err := s.deletedView(time.Now())
	return Result{Deleted: v}, err
}

type deletedRuleChange struct {
	Deleted  *deletedRule
	Targets  []string // Accounts whose backups stay.
	Reviewed string
	Agree    bool
}

func (s *Service) saveDeletedRule(ctx context.Context, c *call, in deletedRuleChange) (Result, error) {
	d := &s.deleted
	v, err := s.deletedView(time.Now())
	if err != nil {
		return Result{}, err
	}
	if in.Deleted == nil || in.Deleted.Mode == expireDeleted && !in.Agree {
		return Result{}, refuse.Invalid
	}
	if err = in.Deleted.validate(); err != nil {
		return Result{}, err
	}
	if in.Reviewed != v.Revision {
		return Result{}, deletedChanged
	}
	s.followDeleted(time.Now())
	rules, err := s.orphans.snapshot()
	if err != nil {
		return Result{}, err
	}
	for name, a := range d.snapshot().Accounts {
		if slices.Contains(in.Targets, name) && rules[a.ID].State == "Running" {
			return Result{}, refuse.Busy
		}
	}
	err = d.change(func(b *deletedBook) error {
		changed := b.deletedRule != *in.Deleted
		b.deletedRule = *in.Deleted
		for name, a := range b.Accounts {
			// The page cannot show an account that nobody can read.
			keep := slices.Contains(in.Targets, name) || a.Keep && s.damaged[name]
			// Another rule, or an account that is no longer kept, starts
			// with a new email and a full week.
			if changed || a.Keep && !keep {
				a.Warned = time.Time{}
			}
			a.Keep = keep
			b.Accounts[name] = a
		}
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	// A removal that still waits belongs to the old rule.
	for _, a := range d.snapshot().Accounts {
		if err = s.stopRemoval(a.ID, a.Keep); err != nil && err != refuse.Busy {
			return Result{}, err
		}
	}
	d.signal()
	return s.showDeleted(ctx, c, noInput{})
}

type deletedChoice struct{ Approval, Confirmation string }

// changeDeleted decides about one deleted account.
func (s *Service) changeDeleted(change func(context.Context, *Tenant, deletedChoice) error) func(context.Context, *call, deletedChoice) (Result, error) {
	return func(ctx context.Context, c *call, in deletedChoice) (Result, error) {
		t := s.registry()[c.account]
		if t == nil || !t.repo.MissingAccount() || t.repo.ID != in.Approval {
			return Result{}, deletedChanged
		}
		// The account may have gone since the last look. Its removal comes later.
		s.followDeleted(time.Now())
		if err := change(ctx, t, in); err != nil {
			return Result{}, err
		}
		return s.showDeleted(ctx, c, noInput{})
	}
}

func (s *Service) removeDeleted(ctx context.Context, t *Tenant, in deletedChoice) error {
	if in.Confirmation != t.repo.Name {
		return refuse.Invalid
	}
	if err := t.deletedIssue(); err != nil {
		return err
	}
	book := s.deleted.snapshot()
	rule, err := s.planRemoval(ctx, t)
	if err != nil {
		return err
	}
	// Another administrator can have kept the account while this one waited.
	return s.deleted.whileUnchanged(book, t.repo.Name, func() error { return s.startRemoval(rule) })
}

func (s *Service) keepDeleted(_ context.Context, t *Tenant, _ deletedChoice) error {
	if err := s.stopRemoval(t.repo.ID, true); err != nil {
		return err
	}
	if err := s.markDeleted(t, true); err != nil {
		return err
	}
	// One can have started between the two.
	return s.stopRemoval(t.repo.ID, true)
}

func (s *Service) releaseDeleted(_ context.Context, t *Tenant, _ deletedChoice) error {
	return s.markDeleted(t, false)
}

func (s *Service) markDeleted(t *Tenant, keep bool) error {
	defer s.deleted.signal()
	return s.deleted.change(func(b *deletedBook) error {
		a, ok := b.Accounts[t.repo.Name]
		if !ok || a.ID != t.repo.ID {
			return deletedChanged
		}
		if a.Keep != keep {
			a.Keep, a.Warned = keep, time.Time{}
		}
		b.Accounts[t.repo.Name] = a
		return nil
	})
}

// stopRemoval withdraws a removal that has not started. Backups that somebody
// keeps do not go by their age either.
func (s *Service) stopRemoval(id string, keep bool) error {
	rules, err := s.orphans.snapshot()
	if err != nil {
		return err
	}
	rule := rules[id]
	if rule.Days != 0 && !keep {
		return nil
	}
	switch rule.State {
	case "Running":
		return refuse.Busy
	case "Scheduled":
		rule.State, rule.Next = "Paused", time.Time{}
		return s.orphans.commit(&rule)
	}
	return nil
}

// planRemoval reads every copy of a deleted account, which can take minutes.
func (s *Service) planRemoval(ctx context.Context, t *Tenant) (orphanRule, error) {
	rules, err := s.orphans.snapshot()
	if err != nil {
		return orphanRule{}, err
	}
	rule := rules[t.repo.ID]
	if rule.State == "Running" || rule.State == "Scheduled" && rule.Days == 0 {
		return orphanRule{}, refuse.Busy
	}
	plan, err := s.reviewOrphan(ctx, t, t.repo.ID, rule.Revision, 0)
	if err != nil {
		return orphanRule{}, err
	}
	rule = plan.schedule(rule)
	rule.Next = time.Now().UTC()
	return rule, nil
}

// startRemoval hands it to the removal worker. The worker checks the account,
// the protections and all copies again.
func (s *Service) startRemoval(rule orphanRule) error {
	err := s.orphans.commit(&rule)
	if err == nil {
		s.orphans.signal()
	}
	return err
}

// whileUnchanged acts only if the rule and the account are still the ones that
// the decision was based on.
func (d *deletedStore) whileUnchanged(book deletedBook, name string, act func() error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.book.deletedRule != book.deletedRule || d.book.Accounts[name] != book.Accounts[name] {
		return deletedChanged
	}
	return act()
}

// removal leaves out a rule for the age of each backup, and the result of an
// earlier time that this account was gone.
func (r orphanRule) removal(since time.Time) orphanRule {
	old := r.Checked.Before(since) && (r.State == "Complete" || r.State == "Blocked" || r.State == "Review")
	if r.Days != 0 || old {
		return orphanRule{}
	}
	return r
}

func (s *Service) followDeleted(now time.Time) {
	missing, tenants := map[string]string{}, s.registry()
	for name, t := range tenants {
		if t.repo.MissingAccount() {
			missing[name] = t.repo.ID
		}
	}
	for name, a := range s.deleted.snapshot().Accounts {
		// Nobody knows about these. Their clock and the choice to keep them stay.
		if s.damaged[name] {
			missing[name] = a.ID
		}
		// Neither gone nor there, for example while the files of cPanel cannot
		// be read. Nobody took back the choice to keep it.
		if t := tenants[name]; a.Keep && t != nil && t.repo.ID == a.ID && missing[name] == "" {
			if _, _, err := account.Metadata(name); err != nil {
				missing[name] = a.ID
			}
		}
	}
	err := s.deleted.change(func(b *deletedBook) error { b.follow(missing, now.UTC()); return nil })
	if err != nil {
		log.Printf("cannot record deleted accounts: %v", err)
	}
}

func (s *Service) deletedLoop(ctx context.Context) {
	tick := time.NewTicker(5 * time.Minute)
	defer tick.Stop()
	for {
		s.checkDeleted(ctx, time.Now(), monitor.SendNotice)
		select {
		case <-ctx.Done():
			return
		case <-s.deleted.wake:
		case <-tick.C:
		}
	}
}

func (s *Service) checkDeleted(ctx context.Context, now time.Time, send func(context.Context, string) error) {
	d := &s.deleted
	steady := s.clockSteady()
	s.followDeleted(now)
	rules, err := s.orphans.snapshot()
	if err != nil {
		return
	}
	book, tenants := d.snapshot(), s.registry()
	var warn, due []string
	for _, name := range slices.Sorted(maps.Keys(book.Accounts)) {
		a, t := book.Accounts[name], tenants[name]
		if ctx.Err() != nil {
			return
		}
		if t == nil || t.repo.ID != a.ID {
			continue
		}
		rule := rules[a.ID].removal(a.Since)
		if rule.State == "Complete" && rule.Kept == 0 {
			if err = s.retire(t); err != nil && !errors.Is(err, refuse.Busy) {
				log.Printf("cannot forget the deleted account %s: %v", name, err)
			}
			continue
		}
		if t.deletedIssue() != nil {
			continue
		}
		if book.warns(a, now) {
			warn = append(warn, name)
		} else if steady && book.expired(a, now) && d.mayStart(name, rule, now) {
			due = append(due, name)
		}
	}
	// First the email, because its week counts from now. Reading the copies of
	// the others can take hours, and the rule can change meanwhile.
	if len(warn) > 0 {
		s.warnDeleted(ctx, book, warn, now, send)
	}
	for _, name := range due {
		if ctx.Err() != nil {
			return
		}
		rule, err := s.planRemoval(ctx, tenants[name])
		if err == nil {
			err = d.whileUnchanged(book, name, func() error { return s.startRemoval(rule) })
		}
		if errors.Is(err, deletedChanged) {
			continue
		}
		if err != nil {
			log.Printf("cannot remove the backups of the deleted account %s: %v", name, err)
		}
		d.result(name, err, now)
	}
}

// mayStart waits between attempts. A removal that stopped halfway goes on,
// because in the end every backup has to go.
func (d *deletedStore) mayStart(name string, rule orphanRule, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if last := d.failed[name].at; !last.IsZero() && now.Sub(last) < time.Hour {
		return false
	}
	switch rule.State {
	case "", "Interrupted", "Paused":
		return true
	case "Blocked", "Review":
		return now.Sub(rule.Checked) >= 24*time.Hour
	case "Complete":
		return !rule.Until.IsZero() && !now.Before(rule.Until)
	}
	return false
}

func (d *deletedStore) result(name string, err error, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	failed := maps.Clone(d.failed)
	if delete(failed, name); err != nil && !errors.Is(err, refuse.Busy) {
		if failed == nil {
			failed = map[string]deletedFailure{}
		}
		failed[name] = deletedFailure{now, orphanProblem(err)}
	}
	d.failed = failed
}

// The clock towards the removal only starts after the mail server took the email.
func (s *Service) warnDeleted(ctx context.Context, book deletedBook, names []string, now time.Time, send func(context.Context, string) error) {
	d, tenants := &s.deleted, s.registry()
	key, lines := "mail_deleted_ask", []string{}
	for _, name := range names {
		line := name
		if domain := tenants[name].repo.Domain; domain != "" {
			line += " (" + domain + ")"
		}
		if book.Mode == expireDeleted {
			key = "mail_deleted"
			a := book.Accounts[name]
			a.Warned = now
			line += ": " + book.due(a, now).Format(time.DateOnly)
		}
		lines = append(lines, line)
	}
	// Without a place to note it, the same email would go out every few minutes.
	err := d.writable()
	if err == nil {
		err = send(ctx, monitor.ComposeNotice(book.Email, key, "{accounts}", strings.Join(lines, "\n")))
	}
	if err != nil {
		log.Printf("the email about deleted accounts was not sent: %v", err)
	} else if err = d.change(func(b *deletedBook) error {
		if b.deletedRule != book.deletedRule {
			return nil
		}
		for _, name := range names {
			if a := b.Accounts[name]; a == book.Accounts[name] {
				a.Warned = now.UTC()
				b.Accounts[name] = a
			}
		}
		return nil
	}); err != nil {
		log.Printf("cannot record the email about deleted accounts: %v", err)
	}
	d.mu.Lock()
	d.mailFailed = err != nil
	d.mu.Unlock()
}

// retire forgets an account after its last backup is gone. The saved record
// keeps the old storage path from being used for a new account of that name.
func (s *Service) retire(t *Tenant) error {
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.retired || t.switching || t.managing || t.orphanID != "" || t.cancel != nil || len(t.browsing) != 0 || historyBusy(t.state) {
		return refuse.Busy
	}
	a := t.storageRepo().Account
	if s.registry()[a.Name] != t || len(a.History) > 0 || len(t.state.Points) > 0 || !system.Digest.MatchString(a.ID) {
		return nil // Older histories keep the account in the list.
	}
	if err = a.Vacant(); err != nil {
		return err
	}
	if err = os.MkdirAll(retiredDir, 0700); err != nil {
		return err
	}
	if err = system.WriteJSON(filepath.Join(retiredDir, a.Name+"-"+a.ID+".json"), a); err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(system.ConfigDir, a.Name+".json")); err != nil {
		return err
	}
	t.retired = true
	s.registryMu.Lock()
	tenants := maps.Clone(s.tenants)
	delete(tenants, a.Name)
	s.tenants = tenants
	s.registryMu.Unlock()
	log.Printf("the deleted account %s has no backups left and was removed from the list", a.Name)
	// Job history, lists of backups and the storage cache.
	return os.RemoveAll(filepath.Join(system.DataDir, a.ID))
}

// usedBefore tells whether a removed account left an empty repository at the
// usual path of this name.
func usedBefore(name string) (bool, error) {
	old, err := filepath.Glob(filepath.Join(retiredDir, name+"-*.json"))
	return len(old) > 0, err
}
