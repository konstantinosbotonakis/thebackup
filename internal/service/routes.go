package service

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"time"

	"thebackup/internal/mfa"
	"thebackup/internal/refuse"
	"thebackup/internal/system"

	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// routes lists everything that can be asked of the service, and who may ask.
// What a handler checks beyond that depends on the account.
func (s *Service) routes() *table {
	t := &table{router: routing.New(), inputs: map[string]reflect.Type{}, fields: map[string]reflect.StructField{}}
	// A request may last as long as its work. The server has its own limits.
	all := group{t, t.router.Timeout(0)}.with(web.MiddlewareFunc(t.read), web.MiddlewareFunc(s.known))

	// Two-step verification comes before everything else.
	all.factor(s, "mfaStatus", s.factorStatus)
	all.factor(s, "mfaLock", s.lockFactor)
	all.factor(s, "mfaUnlock", s.unlockFactor)
	all.factor(s, "mfaBegin", s.beginFactor)
	all.factor(s, "mfaCancel", s.cancelFactor)
	all.factor(s, "mfaConfirm", s.confirmFactor)
	all.factor(s, "mfaPolicy", justVerified(s.saveFactorPolicy))
	all.factor(s, "mfaCodes", justVerified(s.newFactorCodes))
	all.factor(s, "mfaRemove", justVerified(s.removeFactor))
	all.factor(s, "mfaManage", justVerified(s.listFactors))
	all.factor(s, "mfaInvite", justVerified(s.inviteFactor))
	all.factor(s, "mfaRelease", justVerified(s.releaseFactor))
	all.factor(s, "mfaSignOut", justVerified(s.signOutFactor))

	// Then the privacy notices.
	verified := all.with(web.MiddlewareFunc(s.verified))
	verified.post("privacy", s.readNotices)
	verified.post("acceptPrivacy", s.acceptNotices)
	verified.with(web.MiddlewareFunc(onlyAdministrator)).post("savePrivacy", s.saveNotices)

	informed := verified.with(web.MiddlewareFunc(s.informed))
	informed.download("fetch", s.fetch)
	informed.download("historyDownload", s.downloadHistory)
	administrator := informed.with(web.MiddlewareFunc(onlyAdministrator))
	for name, a := range actions {
		if a.who == accounts {
			informed.post(name, s.legacy)
		} else {
			administrator.post(name, s.legacy)
		}
	}

	// Anything else. Nobody but the administrator learns that it does not exist.
	administrator.post("", unknown)
	administrator.post("{action}", unknown)
	every := make([]reflect.StructField, 0, len(t.fields))
	for _, name := range slices.Sorted(maps.Keys(t.fields)) {
		every = append(every, t.fields[name])
	}
	t.any = reflect.StructOf(every)
	return t
}

func unknown(context.Context, *call, noInput) (Result, error) { return Result{}, refuse.Invalid }

// table is the list of everything that can be asked of the service. Next to
// each action it learns the fields of its input.
type table struct {
	router *routing.Router
	inputs map[string]reflect.Type // By action.
	fields map[string]reflect.StructField
	any    reflect.Type // One struct with every field of every input.
}

// group is a part of the table whose actions share their middleware.
type group struct {
	*table
	route *routing.Router
}

func (g group) with(steps ...web.Middleware) group {
	return group{g.table, g.route.Middleware(steps...)}
}

// add gives an action its two addresses. The page always names the open
// account, also for actions that concern the whole server.
func (g group) add(action string, input reflect.Type, handler web.Handler) {
	g.inputs[action] = input
	for _, field := range slices.Concat(reflect.VisibleFields(input), reflect.VisibleFields(reflect.TypeFor[common]())) {
		if field.Anonymous || !field.IsExported() {
			continue
		}
		known, ok := g.fields[field.Name]
		if ok && known.Type != field.Type {
			panic(action + ": another action has a different " + field.Name)
		}
		g.fields[field.Name] = reflect.StructField{Name: field.Name, Type: field.Type, Tag: field.Tag}
	}
	g.route.Post("/"+action, handler)
	g.route.Post("/accounts/{account}/"+action, handler)
}

// check reads a body as if it was meant for every action at once.
func (t *table) check(body []byte) error {
	return system.ReadJSON(bytes.NewReader(body), reflect.New(t.any).Interface())
}

// post adds an action whose handler returns a part of the result.
func (g group) post[In any](action string, run func(context.Context, *call, In) (Result, error)) {
	g.add(action, reflect.TypeFor[In](), func(r *web.Request) *web.Response {
		c := callOf(r)
		var in In
		err := json.Unmarshal(c.body, &in)
		if err != nil {
			return c.refused(unreadable)
		}
		res, err := run(r, c, in)
		if err != nil {
			return c.refused(err)
		}
		return c.reply(res)
	})
}

// download adds an action whose handler opens a file.
func (g group) download[In any](action string, run func(context.Context, *call, In) (*os.File, string, error)) {
	g.add(action, reflect.TypeFor[In](), func(r *web.Request) *web.Response {
		c := callOf(r)
		var in In
		err := json.Unmarshal(c.body, &in)
		if err != nil {
			return c.refused(unreadable)
		}
		file, name, err := run(r, c, in)
		if err != nil {
			return c.refused(err)
		}
		return c.send(r, file, name)
	})
}

// noInput is for actions that need nothing but their name.
type noInput struct{}

// factor adds an action of the two-step verification. Its handler runs with
// the store locked and knows who asks.
func (g group) factor[In any](s *Service, action string, run func(*call, proof, In, time.Time) (*mfa.View, error)) {
	g.add(action, reflect.TypeFor[In](), func(r *web.Request) *web.Response {
		c := callOf(r)
		var in In
		if json.Unmarshal(c.body, &in) != nil {
			return c.refused(unreadable)
		}
		s.factors.mu.Lock()
		defer s.factors.mu.Unlock()
		now := time.Now()
		p, err := s.proof(c, now)
		if err != nil {
			return c.refused(err)
		}
		view, err := run(c, p, in, now)
		if err != nil {
			return c.refused(err)
		}
		return c.security(view)
	})
}

// justVerified asks again when the last code is more than a few minutes old.
func justVerified[In any](run func(*call, proof, In, time.Time) (*mfa.View, error)) func(*call, proof, In, time.Time) (*mfa.View, error) {
	return func(c *call, p proof, in In, now time.Time) (*mfa.View, error) {
		switch {
		case p.recent(now):
			return run(c, p, in, now)
		case p.view.Enrolled:
			return p.challenge(), nil
		}
		return nil, refuse.Denied
	}
}
