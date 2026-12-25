package service

import (
	"slices"

	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) visiblePoints(uid uint32, s job.State) []storage.Point {
	if uid == 0 {
		return s.Points
	}
	access := map[string]bool{
		"home": true, "mail": true, "directory": true, "account": true,
		"mysqlUsers": t.dbUserAccess(uid, s, plan.MySQLEngine), "postgresUsers": t.dbUserAccess(uid, s, plan.PostgresEngine),
		"mailboxes":  t.mailboxAccess(uid, s),
		"forwarders": t.forwardAccess(uid, s) != (job.ForwardGrants{}),
		"mysql":      t.databaseAccess(uid, s, plan.MySQLEngine), "postgres": t.databaseAccess(uid, s, plan.PostgresEngine),
		"dns": t.dnsAccess(uid, s), "cron": t.cronAccess(uid, s), "ssl": t.sslAccess(uid, s), "ftp": t.ftpAccess(uid, s),
	}
	for _, k := range plan.RouteKinds {
		access[string(k)] = t.routeAccess(uid, s, k)
	}
	if t.grantStamp(uid) != "" {
		access["home"] = t.permits(uid, "browse", true)
		access["mail"] = access["home"] || t.mailAccess(uid, s)
	}
	var out []storage.Point
	for _, p := range s.Points {
		if p.Partial {
			p.Parts = slices.DeleteFunc(slices.Clone(p.Parts), func(part string) bool {
				return !access[part] || plan.RouteKind(part).Valid() && !mail.Has(p.MailRules, plan.RouteKind(part)) || part == "mysqlUsers" && !p.MySQLUserIndex || part == "postgresUsers" && !p.PostgresUserIndex || part == "mailboxes" && !p.MailboxIndex || part == "ftp" && !p.FTPIndex || part == "forwarders" && !p.ForwardIndex
			})
			if len(p.Parts) == 0 {
				continue
			}
		}
		// Comparison needs a stable identifier within this account only.
		if p.Group != "" {
			p.Group = system.ReviewDigest([]string{t.repo.ID, p.Group})
		}
		p.Archive = nil
		p.LockDays = 0
		p.PlanID, p.Original, p.Tree, p.RunID = "", "", "", ""
		p.SelectedDatabases, p.SkippedDatabases = 0, 0
		p.MySQLUserIndex = p.MySQLUserIndex && access["mysqlUsers"]
		p.PostgresUserIndex = p.PostgresUserIndex && access["postgresUsers"]
		p.MailboxIndex = p.MailboxIndex && access["mailboxes"]
		for _, k := range plan.RouteKinds {
			p.MailRules.Set(k, mail.Has(p.MailRules, k) && access[string(k)])
		}
		p.ForwardIndex = p.ForwardIndex && access["forwarders"]
		p.FTPIndex = p.FTPIndex && t.ftpAccess(uid, s)
		out = append(out, p)
	}
	return out
}
