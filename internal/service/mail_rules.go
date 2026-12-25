package service

import (
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/plan"
)

func (t *Tenant) routeAccess(uid uint32, s job.State, k plan.RouteKind) bool {
	return k.Valid() && t.permits(uid, string(k), mail.Has(s.MailRules, k))
}
