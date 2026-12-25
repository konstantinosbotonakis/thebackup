package service

import (
	"context"
	"encoding/json"
	"net/http"
	"path"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/system"

	"go.laravel.com/web"
)

// The middleware of the routes, in the order in which a request meets it.
// Each one answers itself or passes the request on.

var pilotLimits = refuse.New(http.StatusForbidden, "This pilot covers only its own accounts and a shorter list of actions.")
var sessionEnded = refuse.New(http.StatusForbidden, "Session ended. Refresh to continue.")

// read takes the action and the account from the address, and refuses a body
// with a field that no action has. Action and account are such fields, so
// nobody can name two of them.
func (t *table) read(r *web.Request, next web.Next) *web.Response {
	c := callOf(r)
	c.action, c.account = path.Base(r.Route().URI), r.PathValue("account")
	if strings.HasPrefix(c.action, "{") || c.action == "/" {
		c.action = r.PathValue("action")
	}
	if c.unread != nil || t.check(c.body) != nil || json.Unmarshal(c.body, &c.common) != nil {
		return c.refused(unreadable)
	}
	return next(r)
}

// known applies the limits of a pilot and tells the pages from the command line.
type known struct {
	service *Service
	table   *table
}

func (m known) Handle(r *web.Request, next web.Next) *web.Response {
	c, pilot := callOf(r), m.service.pilot
	if a := m.table.actions[c.action]; pilot != nil && (a == nil || !pilot.permits(c, a.pilot)) {
		return c.refused(pilotLimits)
	}
	if c.client = "cli"; c.panel != "" {
		if !system.Digest.MatchString(c.panel) {
			return c.refused(wrongClient)
		}
		c.client = c.panel
	}
	return next(r)
}

// verified asks for the two-step verification. A session that ends during the
// work takes the answer with it.
func (s *Service) verified(r *web.Request, next web.Next) *web.Response {
	c := callOf(r)
	challenge, err := s.admit(c, time.Now())
	if err != nil {
		return c.refused(err)
	}
	if challenge != nil {
		return c.security(challenge)
	}
	if lease := c.lease; lease != nil && c.common.Auth != nil {
		// A code on the command line covers one request, with its download.
		r.AfterResponse(func() { s.factors.end(lease) })
	}
	res := next(r)
	if c.ended() {
		return c.refused(sessionEnded)
	}
	return res
}

// informed shows new privacy notices before anything else.
func (s *Service) informed(r *web.Request, next web.Next) *web.Response {
	c := callOf(r)
	if c.uid != 0 && s.notices.snapshot().Active() {
		review, err := s.noticeReview(c.uid)
		if err != nil {
			return c.refused(err)
		}
		if review.AcceptedAt == nil {
			return c.reply(Result{Privacy: &review}).WithStatus(http.StatusPreconditionRequired)
		}
	}
	return next(r)
}

func onlyAdministrator(r *web.Request, next web.Next) *web.Response {
	if c := callOf(r); c.uid != 0 {
		return c.refused(refuse.Denied)
	}
	return next(r)
}

// reach finds the account and the role of the caller.
func (s *Service) reach(c *call) error {
	t := s.registry()[c.account]
	if t == nil && c.uid == 0 && s.damaged[c.account] {
		return accountDamaged
	}
	if t == nil {
		return refuse.Denied
	}
	c.tenant, c.role, c.grant = t, t.storageRepo().Role(c.uid), t.grantStamp(c.uid)
	if c.role == "" || c.role == "Reseller" && c.grant == "" || t.repo.Held != nil && c.uid != 0 {
		return refuse.Denied
	}
	// Only one action can read a protected version. The others must not
	// pretend to.
	if c.common.LockSet != "" && c.action != "downloadArchive" && t.repo.Held == nil {
		return refuse.Denied
	}
	return nil
}

// reaches checks the caller before and after the work. A long read may
// overlap a transfer to another reseller, a changed permission or the removal
// of the account.
func (s *Service) reaches(r *web.Request, next web.Next) *web.Response {
	c := callOf(r)
	if err := s.reach(c); err != nil {
		return c.refused(err)
	}
	res := next(r)
	if t := c.tenant; c.uid != 0 && (s.registry()[c.account] != t || t.storageRepo().Role(c.uid) != c.role || t.grantStamp(c.uid) != c.grant) {
		return c.refused(refuse.Denied)
	}
	return res
}

// inUse refuses work with an account that waits for its recovery.
func inUse(r *web.Request, next web.Next) *web.Response {
	if c := callOf(r); c.tenant.repo.Held != nil {
		return c.refused(account.OnHold)
	}
	return next(r)
}

func mayBrowse(r *web.Request, next web.Next) *web.Response {
	if c := callOf(r); c.role == "Reseller" && !c.tenant.permits(c.uid, "browse", true) {
		return c.refused(refuse.Denied)
	}
	return next(r)
}

// startRead takes the only place for reading the backups of this account.
func (t *Tenant) startRead() bool {
	select {
	case t.browsing <- struct{}{}:
		return true
	default:
		return false
	}
}

// awaitRead lets one overlapping preview wait without a server-wide place.
func (t *Tenant) awaitRead(ctx context.Context) bool {
	if !t.previewWaiting.CompareAndSwap(false, true) {
		return false
	}
	defer t.previewWaiting.Store(false)
	select {
	case t.browsing <- struct{}{}:
		return true
	case <-ctx.Done():
	case <-time.After(8 * time.Second):
	}
	return false
}

// reading takes one of the few places for work that opens a backup. One
// customer cannot take them all. With wait, a second preview of the same
// account waits for a moment, without a place.
type reading struct {
	service *Service
	wait    bool
}

func (m reading) Handle(r *web.Request, next web.Next) *web.Response {
	c, s := callOf(r), m.service
	if !c.tenant.startRead() && !(m.wait && c.tenant.awaitRead(r)) {
		return c.refused(refuse.Busy)
	}
	defer func() { <-c.tenant.browsing }()
	if !s.readers.enter(c.uid, cap(s.reads)) {
		return c.refused(refuse.Busy)
	}
	defer s.readers.exit(c.uid)
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return c.refused(refuse.Busy)
	}
	ctx, cancel := context.WithTimeout(r, 2*time.Minute)
	defer cancel()
	return next(r.WithContext(ctx))
}
