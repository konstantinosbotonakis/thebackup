package service

import (
	"context"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/groups"
)

func (t *Tenant) matchGroup(ctx context.Context, f groups.GroupFilter) (groups.Member, bool, error) {
	return evaluate(ctx, f, t.repo.Name, t)
}

func evaluate(ctx context.Context, f groups.GroupFilter, name string, t *Tenant) (groups.Member, bool, error) {
	m, usage, err := sampleAccount(ctx, name, t)
	if err != nil || usage == nil {
		return m, false, err
	}
	match, err := f.Matches(m, usage)
	return m, match, err
}

func sampleAccount(ctx context.Context, name string, t *Tenant) (groups.Member, func() groups.AccountUsage, error) {
	if t != nil && (t.repo.Directory != "" || t.repo.Held != nil || t.view().Off) {
		return groups.Member{}, nil, nil
	}
	who, details, err := account.Metadata(name)
	if err != nil && t != nil && t.repo.MissingAccount() {
		// Deleted in cPanel. Its backups stay, but no job waits for it.
		return groups.Member{}, nil, nil
	}
	if err != nil || t != nil && who != t.repo.Identity {
		return groups.Member{Name: name, New: t == nil}, nil, groups.MissingAttribute
	}
	if t == nil && details.Suspended {
		return groups.Member{}, nil, nil
	}
	m := groups.Member{Identity: who, Name: name, Details: details, New: t == nil}
	if t != nil {
		m.Tags = t.view().Tags
	}
	a := account.Account{Identity: who}
	var usage groups.AccountUsage
	loaded := false
	return m, func() groups.AccountUsage {
		if !loaded {
			loaded = true
			read, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := a.UAPI(read, "Quota", "get_local_quota_info", nil, &usage); err != nil {
				usage = groups.AccountUsage{}
			}
		}
		return usage
	}, nil
}
