package service

import (
	"context"
	"sort"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
)

type Overview struct {
	Off                     bool `json:",omitempty"` // No new backups.
	Pilot                   bool `json:",omitempty"`
	Changed                 bool `json:",omitempty"`
	HistoryCount            int  `json:",omitempty"`
	Missing                 bool `json:",omitempty"`
	Held                    bool `json:",omitempty"`
	ExpiryHold              bool `json:",omitempty"`
	Copies                  []string
	Directory               bool
	Name, Role, Destination string
	Domain                  string `json:",omitempty"`
	Count                   int
	Latest, Full            *storage.Point
	Active, Failed          bool
	Damaged                 bool `json:",omitempty"` // Its saved files cannot be read.
	Suspended               bool `json:",omitempty"` // In WHM. The account's own schedule waits.
}

// listAccounts shows every caller the accounts that belong to them.
func (s *Service) listAccounts(_ context.Context, c *call, _ noInput) (Result, error) {
	var res Result
	uid := c.uid
	res.SecurityEnabled = s.factors.enabled()
	res.PrivacyEnabled = uid != 0 && s.notices.snapshot().Active()
	for _, t := range s.registry() {
		r := t.storageRepo()
		role := r.Role(uid)
		if role == "" {
			continue
		}
		policy := t.resellers.snapshot()
		state := t.view()
		state.Points = t.visiblePoints(uid, state)
		if role == "Reseller" && (t.storageRepo().ResellerVersion != r.ResellerVersion || t.resellers.snapshot().Revision != policy.Revision || r.Role(uid) != role) {
			continue
		}
		dest, _, remote := strings.Cut(t.repo.Repo, ":")
		if strings.HasPrefix(t.repo.Repo, "/") || !remote {
			dest = "local"
		}
		item := Overview{Off: state.Off, Pilot: s.pilot != nil, Directory: t.repo.Directory != "", Name: t.repo.Name, Domain: r.Domain, Role: role, Destination: strings.ToUpper(dest), Count: len(state.Points), Active: active(state), Failed: lastFailed(state)}
		if uid == 0 {
			item.Held = t.repo.Held != nil
			item.Missing = t.repo.MissingAccount()
			item.HistoryCount = len(r.History)
			if !item.Missing && t.repo.Directory == "" {
				if who, details, err := account.Metadata(r.Name); err == nil {
					item.Changed, item.Suspended = who != r.Identity, details.Suspended
					t.note(details.Suspended, time.Time{}, time.Now())
				}
			}
			item.ExpiryHold = state.ExpiryHold
			for _, cp := range t.storageRepo().Copies {
				item.Copies = append(item.Copies, cp.Label)
			}
		}
		if item.Count > 0 {
			item.Latest = &state.Points[0]
			for i, pt := range state.Points {
				if !pt.Partial {
					item.Full = &state.Points[i]
					break
				}
			}
		}
		res.Accounts = append(res.Accounts, item)
	}
	if len(res.Accounts) == 0 && uid != 0 {
		return res, refuse.Denied
	}
	if uid == 0 {
		for name := range s.damaged {
			res.Accounts = append(res.Accounts, Overview{Name: name, Role: "Administrator", Damaged: true})
		}
	}
	if uid == 0 && s.pilot == nil {
		// Only a hint on the page. The window reads and reports the list itself.
		tenants := s.registry()
		if names, err := groupNames(tenants, true); err == nil {
			res.Others = len(names) - len(tenants)
		}
		// The window reports a rule that cannot be read.
		res.Deleted, _ = s.deletedView(time.Now())
	}
	sort.Slice(res.Accounts, func(i, j int) bool { return res.Accounts[i].Name < res.Accounts[j].Name })
	return res, nil
}
