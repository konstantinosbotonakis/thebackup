package main

import (
	"context"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

// Bind the opt-in to a root-managed profile, not a path from the browser.
// Changing the configured destination requires saving a new selection.
func (g *GroupJob) bindProfile() error {
	if g.Enrol == "" {
		g.Profile = ""
		return nil
	}
	if g.Filter.Status == "suspended" {
		return invalid
	}
	dests, err := profiles()
	if err != nil {
		return err
	}
	path, ok := dests[g.Enrol]
	if !ok {
		return invalid
	}
	hash := reviewDigest([]string{g.Enrol, path})
	if g.Profile != "" && g.Profile != hash {
		return groupChanged
	}
	g.Profile = hash
	return nil
}

// A name in cPanel's directory is only a candidate. It never grants
// access or enters the service registry until enrolment succeeds.
func groupNames(tenants map[string]*Tenant, discover bool) ([]string, error) {
	names := slices.Collect(maps.Keys(tenants))
	if discover {
		files, err := os.ReadDir("/var/cpanel/users")
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			name := f.Name()
			// cPanel keeps its own defaults in a file named system.
			if f.Type().IsRegular() && username.MatchString(name) && name != "root" && name != "system" && tenants[name] == nil {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names, nil
}

func (s *Service) enrolMember(ctx context.Context, g GroupJob, who Identity, parent *groupRun) (*Tenant, error) {
	if g.Enrol == "" || g.Profile == "" || who.Name == "" {
		return nil, invalid
	}
	lock, err := acquire("enrol.lock")
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if s.registry()[who.Name] != nil {
		return nil, groupChanged
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	target := &Tenant{repo: Repository{Account: Account{Identity: who}}}
	member, match, err := target.matchGroup(ctx, g.Filter)
	if err != nil || !match || member.Suspended {
		return nil, groupChanged
	}
	dests, err := profiles()
	if err != nil {
		return nil, err
	}
	path, ok := dests[g.Enrol]
	if !ok || reviewDigest([]string{g.Enrol, path}) != g.Profile {
		return nil, groupChanged
	}
	jobs := s.groups.snapshot()
	current, err := findGroup(jobs, g.Plan.ID)
	if err != nil || current.Version != g.Version || current.Plan.Disabled || parent != nil && !parent.currentParent(jobs) {
		return nil, groupChanged
	}
	if err = prepareStorage(path); err != nil {
		return nil, err
	}
	// A new namespace even for a reused name. Normal enrolment and former
	// accounts' keys, repositories and reseller access are never inherited.
	id := token()
	repo := strings.TrimSuffix(path, "/") + "/" + who.Name + "-" + id
	if !validRepo(repo) {
		return nil, invalid
	}
	if err = initialise(ctx, Account{Identity: who, ID: id, Repo: repo, Open: true, Domain: member.Domain}); err != nil {
		return nil, err
	}
	if err = s.reloadTenant(who.Name); err != nil {
		return nil, err
	}
	t := s.registry()[who.Name]
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	state.allowCustomer()
	if err = t.save(state); err != nil {
		return nil, err
	}
	return t, nil
}
