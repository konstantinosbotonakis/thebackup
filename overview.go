package main

import (
	"context"
	"sort"
	"strings"
	"time"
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
	Latest, Full            *Point
	Active, Failed          bool
}

// listAccounts shows every caller the accounts that belong to them.
func (s *Service) listAccounts(_ context.Context, q Request, uid uint32) (Result, error) {
	var res Result
	res.PrivacyEnabled = uid != 0 && s.notices.snapshot().active()
	for _, t := range s.registry() {
		r := t.storageRepo()
		role := r.role(uid)
		if role == "" {
			continue
		}
		policy := t.resellers.snapshot()
		state := t.view()
		state.Points = t.visiblePoints(uid, state)
		if role == "Reseller" && (t.storageRepo().ResellerVersion != r.ResellerVersion || t.resellers.snapshot().Revision != policy.Revision || r.role(uid) != role) {
			continue
		}
		dest, _, remote := strings.Cut(t.repo.Repo, ":")
		if strings.HasPrefix(t.repo.Repo, "/") || !remote {
			dest = "local"
		}
		item := Overview{Off: state.Off, Pilot: s.pilot != nil, Directory: t.repo.Directory != "", Name: t.repo.Name, Domain: r.Domain, Role: role, Destination: strings.ToUpper(dest), Count: len(state.Points), Active: state.active(), Failed: state.lastFailed()}
		if uid == 0 {
			item.Held = t.repo.Held != nil
			item.Missing = t.repo.missingAccount()
			item.HistoryCount = len(r.History)
			item.Changed = !item.Missing && r.changedIdentity()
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
		return res, denied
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
