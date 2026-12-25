package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
)

// callFor is the request as the middleware hands it to a handler.
func callFor(q Request, uid uint32) *call {
	body, err := json.Marshal(q)
	if err != nil {
		panic(err)
	}
	return &call{uid: uid, action: q.Action, account: q.Account, body: body, lease: q.lease, common: common{Enqueue: q.Enqueue, Acceptance: q.Acceptance}}
}

func input[In any](c *call) In {
	var in In
	if err := json.Unmarshal(c.body, &in); err != nil {
		panic(err)
	}
	return in
}

// request asks for one change of an account or one job. A restore starts
// after its review here, because the review needs cPanel.
func (t *Tenant) request(q Request, uid uint32, role string, now time.Time) error {
	c := callFor(q, uid)
	c.tenant, c.role, c.grant, c.at = t, role, t.grantStamp(uid), now
	s := &Service{wake: make(chan struct{}, 1), reads: make(chan struct{}, 1)}
	table := s.routes()
	if uid != 0 && table.stepsOf(q.Action)["onlyAdministrator"] {
		return refuse.Denied
	}
	switch q.Action {
	case "scheduled":
		return c.scheduled()
	case "restoreDNS":
		return c.queueZone(input[zoneRestore](c))
	case "restoreCron":
		return c.queueCron(input[cronRestore](c))
	case "restoreSSL":
		return c.queueSite(input[siteRestore](c))
	case "restoreFTP":
		return c.queueFTP(input[loginRestore](c))
	case "restoreMail":
		return c.queueMessages(input[messageRestore](c))
	case "restoreMailbox":
		return c.queueMailbox(input[mailboxRestore](c))
	case "restoreForwarders", "undoForwarders":
		return c.queueForwarders(input[forwardChange](c), q.Action == "undoForwarders")
	case "restoreMailRules", "undoMailRules":
		return c.queueMailRules(input[ruleReview](c), q.Action == "undoMailRules")
	case "restoreDBUser":
		return c.queueDBUser(input[dbUserRestore](c))
	}
	if table.actions[q.Action] == nil {
		return refuse.Invalid
	}
	_, err := table.actions[q.Action].run(context.Background(), c)
	return err
}

// stepsOf names the middleware of the route of an action.
func (t *table) stepsOf(action string) map[string]bool {
	steps := map[string]bool{}
	for _, route := range t.router.Routes() {
		if route.URI == "/accounts/{account}/"+action {
			for _, name := range route.Middleware {
				steps[name[strings.LastIndex(name, ".")+1:]] = true
			}
		}
	}
	return steps
}

// dispatch asks the whole service, without the two-step verification and the
// notices, and returns the error itself instead of its text.
func (s *Service) dispatch(ctx context.Context, q Request, uid uint32) (Result, error) {
	c, table := callFor(q, uid), s.routes()
	steps := table.stepsOf(q.Action)
	if uid != 0 && (steps["onlyAdministrator"] || len(steps) == 0) {
		return Result{}, refuse.Denied
	}
	if len(steps) == 0 {
		return Result{}, refuse.Invalid
	}
	if steps["reaches"] {
		if err := s.reach(c); err != nil {
			return Result{}, err
		}
		if steps["inUse"] && c.tenant.repo.Held != nil {
			return Result{}, account.OnHold
		}
	}
	return table.actions[q.Action].run(ctx, c)
}
