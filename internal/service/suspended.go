package service

import (
	"time"

	"thebackup/internal/account"
)

// suspension is what the service remembers about an account that WHM suspended.
// Its own schedule and its alarms wait. Shared jobs choose for themselves.
type suspension struct {
	now     bool
	resumed time.Time
}

// suspended reads the present state from cPanel.
func (t *Tenant) suspended(now time.Time) bool {
	if t.repo.Directory != "" || t.repo.Held != nil {
		return false
	}
	since, suspended := account.SuspendedNow(t.repo.Name)
	t.note(suspended, since, now)
	return suspended
}

// note keeps the first moment of a suspension as the last look at the schedule.
// One of the runs since then is made up once the account is active, also when
// the service started again in between.
func (t *Tenant) note(suspended bool, since, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if suspended && !since.IsZero() && since.Before(t.state.Seen) {
		t.state.Seen = since
	}
	if t.suspension.now && !suspended {
		// The age of the last backup counts from here, or the first look
		// afterwards would raise an alarm.
		t.suspension.resumed = now
	}
	t.suspension.now = suspended
}

func (t *Tenant) resumedAt() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.suspension.resumed
}

// refuseSuspended is the answer to somebody who starts a backup by hand.
func (t *Tenant) refuseSuspended() error {
	if t.repo.Directory == "" {
		if _, suspended := account.SuspendedNow(t.repo.Name); suspended {
			return account.Suspended
		}
	}
	return nil
}
