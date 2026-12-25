package main

import (
	"errors"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// A reseller must be explicitly bound to each account. Server rules never
// enrol a customer or silently follow a transfer to another owner.
const resellerFile = "reseller-defaults"

var resellerChanged = refuse(http.StatusConflict, "The owner or permissions changed. Review access again.")
var resellerInvalid = refuse(http.StatusBadRequest, "Check the permissions and the current account owner.")
var resellerKeys = []string{"backup", "browse", "copy", "download", "original", "mysqlRestore", "mysqlReplace", "mysqlDownload", "mysqlUsers", "postgresRestore", "postgresReplace", "postgresDownload", "postgresUsers", "mail", "mailboxes", "mailRestrictions", "forwarders", "domainForwarders", string(defaultAddresses), string(globalFilters), string(mailboxFilters), "dns", "ssl", "ftp", "cron"}

type resellerRules map[string]string
type resellerPolicy struct {
	Revision string
	Defaults resellerRules
}
type resellerAccess struct {
	resellerPolicy
	Owner, GrantedTo, Approval string
	Active, OnDemand           bool
	Overrides                  resellerRules
	Effective                  map[string]bool
}

func (rules resellerRules) valid(global bool) bool {
	for key, value := range rules {
		if !slices.Contains(resellerKeys, key) || value != "allow" && value != "deny" && !(global && value == "never") {
			return false
		}
	}
	return true
}
func (a Account) validReseller() bool {
	if a.ResellerVersion != "" && !digest.MatchString(a.ResellerVersion) {
		return false
	}
	if a.Reseller == nil {
		return len(a.ResellerRules) == 0
	}
	owner := a.Reseller
	return a.Directory == "" && owner.Name != a.Name && owner.Name != "root" && username.MatchString(owner.Name) && owner.UID != 0 && owner.UID != a.UID && owner.GID != 0 && owner.Created != "" && filepath.IsAbs(owner.Home) && a.ResellerRules.valid(false) && (len(a.ResellerRules) == 0 || a.ResellerVersion != "")
}
func loadResellerPolicy(dir string) (resellerPolicy, error) {
	var p resellerPolicy
	path := filepath.Join(dir, resellerFile)
	if err := private(path, false); errors.Is(err, os.ErrNotExist) {
		return p, nil
	} else if err != nil {
		return p, err
	}
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	if readJSON(f, &p) != nil || !digest.MatchString(p.Revision) || p.Defaults == nil || !p.Defaults.valid(true) {
		return resellerPolicy{}, invalid
	}
	return p, nil
}

type resellerStore struct {
	current atomic.Pointer[resellerPolicy]
}

func (s *resellerStore) snapshot() resellerPolicy {
	if s != nil {
		if p := s.current.Load(); p != nil {
			return *p
		}
	}
	return resellerPolicy{}
}
func (p resellerPolicy) enrollmentApproval(account, owner Identity) string {
	return reviewDigest([]any{account, owner, p.Revision})
}

func (p resellerPolicy) allows(overrides resellerRules, key string, onDemand bool) bool {
	if !slices.Contains(resellerKeys, key) {
		return false
	}
	if (key == "mysqlReplace" || key == "postgresReplace") && !p.allows(overrides, strings.TrimSuffix(key, "Replace")+"Restore", onDemand) {
		return false
	}
	if key == "mailRestrictions" && !p.allows(overrides, "mailboxes", onDemand) {
		return false
	}
	if (key == "copy" || key == "download" || key == "original") && !p.allows(overrides, "browse", onDemand) {
		return false
	}
	rule := p.Defaults[key]
	if rule == "never" {
		return false
	}
	if override := overrides[key]; override != "" {
		rule = override
	}
	if rule != "" {
		return rule == "allow"
	}
	// Backwards-compatible behaviour for enrol --reseller.
	return key == "browse" || key == "copy" || key == "download" || key == "backup" && onDemand
}

func (p resellerPolicy) rights(a Account, onDemand bool) map[string]bool {
	capabilities := make(map[string]bool, len(resellerKeys))
	for _, key := range resellerKeys {
		capabilities[key] = p.allows(a.ResellerRules, key, onDemand)
	}
	return capabilities
}

// The dispatch and worker boundaries verify both live identities. Keep
// individual capability checks free of filesystem I/O when rendering lists.
func (t *Tenant) permits(uid uint32, key string, accountGrant bool) bool {
	if t.repo.Directory != "" || t.repo.Held != nil {
		return false
	}
	if uid == 0 {
		return true
	}
	if uid == t.repo.UID {
		return accountGrant
	}
	a := t.storageRepo().Account
	return a.Reseller != nil && a.Reseller.UID == uid && t.resellers.snapshot().allows(a.ResellerRules, key, accountGrant)
}

func (t *Tenant) grantStamp(uid uint32) string {
	if uid == 0 || uid == t.repo.UID {
		return ""
	}
	a := t.storageRepo().Account
	if a.Reseller == nil || a.Reseller.UID != uid {
		return ""
	}
	return reviewDigest([]any{a.ID, *a.Reseller, a.ResellerVersion, t.resellers.snapshot().Revision})
}

func (t *Tenant) ownsJob(uid uint32, j Job) bool {
	if j.UID != uid {
		return false
	}
	if uid == 0 || uid == t.repo.UID {
		return j.Grant == ""
	}
	return j.Grant != "" && j.Grant == t.grantStamp(uid)
}
func (t *Tenant) liveGrant(j Job) bool {
	if j.Grant == "" {
		return j.UID == 0 || j.UID == t.repo.UID
	}
	return t.ownsJob(j.UID, j) && t.storageRepo().role(j.UID) == "Reseller"
}

func (s *Service) reviewReseller(t *Tenant) (resellerAccess, Identity) {
	a := t.storageRepo().Account
	v := resellerAccess{resellerPolicy: s.resellers.snapshot(), OnDemand: t.view().OnDemand, Overrides: a.ResellerRules}
	if a.Reseller != nil {
		v.GrantedTo = a.Reseller.Name
	}
	var candidate Identity
	current, name, err := identify(a.Name)
	if err == nil && current == a.Identity && name != "root" && name != a.Name {
		if owner, _, e := identify(name); e == nil && owner.UID != a.UID {
			candidate = owner
			v.Owner = name
			v.Active = a.Reseller != nil && *a.Reseller == owner
		}
	}
	if !v.Active {
		a.ResellerRules = nil
	}
	v.Effective = v.rights(a, v.OnDemand)
	v.Approval = reviewDigest([]any{a.ID, a.Identity, a.Reseller, a.ResellerVersion, candidate, v.resellerPolicy, v.OnDemand, v.Overrides})
	return v, candidate
}

// Invalidate the previous grant's queued work and unconsumed reviews.
// Already-committing mutations must finish their own verification.
func (t *Tenant) invalidateDelegation() {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	updated := false
	for id, ticket := range t.tickets {
		if ticket.uid != 0 && ticket.uid != t.repo.UID {
			delete(t.tickets, id)
		}
	}
	for i, j := range state.Jobs {
		if j.Grant == "" || t.ownsJob(j.UID, j) {
			continue
		}
		if !j.active() {
			if j.State == "Completed" && time.Since(j.Finished) < lifetime && digest.MatchString(j.ID) && !slices.ContainsFunc(state.Jobs, func(other Job) bool { return other.active() && other.Parent == j.ID }) {
				t.expireGrantArtifacts(j)
			}
			continue
		}
		if j.State == "Running" {
			if !j.committing() && t.cancel != nil {
				t.cancel()
			}
			continue
		}
		if !updated {
			state.Jobs = slices.Clone(state.Jobs)
			updated = true
		}
		state.Jobs[i].State = "Cancelled"
		state.Jobs[i].DBUser = nil
		state.Jobs[i].Paused = false
		state.Jobs[i].Finished = time.Now()
		state.Jobs[i].Problem = "Reseller permissions changed."
	}
	if updated {
		if err := t.save(state); err != nil {
			// The new grant is already authoritative. Worker admission also
			// rejects the stale receipt on restart.
			log.Print("unable to record a cancelled reseller request")
		}
	}
}

func (s *Service) resellerAction(q Request, uid uint32) (Result, error) {
	if uid != 0 {
		return Result{}, denied
	}
	if q.Action == "resellerDefaults" {
		return Result{Reseller: &resellerAccess{resellerPolicy: s.resellers.snapshot()}}, nil
	}
	tenants := s.registry()
	t := tenants[q.Account]
	if q.Action != "saveResellerDefaults" && (t == nil || t.repo.Directory != "" || t.repo.Held != nil) {
		return Result{}, denied
	}
	if q.Action == "resellerPermissions" {
		v, _ := s.reviewReseller(t)
		return Result{Reseller: &v}, nil
	}
	lock, err := acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	if q.Action == "saveResellerDefaults" {
		old := s.resellers.snapshot()
		if q.Approval != old.Revision {
			return Result{}, resellerChanged
		}
		if q.Rules == nil || !q.Rules.valid(true) {
			return Result{}, resellerInvalid
		}
		if !maps.Equal(old.Defaults, q.Rules) {
			next := resellerPolicy{token(), maps.Clone(q.Rules)}
			if err = writeJSON(filepath.Join(configDir, resellerFile), next); err != nil {
				return Result{}, err
			}
			s.resellers.current.Store(&next)
			for _, tenant := range tenants {
				if tenant.storageRepo().Reseller != nil {
					tenant.invalidateDelegation()
				}
			}
			s.signal()
		}
		return Result{Reseller: &resellerAccess{resellerPolicy: s.resellers.snapshot()}}, nil
	}
	a, err := loadAccount(q.Account)
	if err != nil || a.ID != t.repo.ID || a.Identity != t.repo.Identity || a.Held != nil || a.ResellerVersion != t.storageRepo().ResellerVersion {
		return Result{}, resellerChanged
	}
	v, owner := s.reviewReseller(t)
	if v.Approval != q.Approval {
		return Result{}, resellerChanged
	}
	switch q.Action {
	case "revokeReseller":
		if a.Reseller == nil {
			return Result{}, missing
		}
		a.Reseller = nil
		a.ResellerRules = nil
	case "saveReseller":
		if v.Owner == "" || q.Target != v.Owner || q.Rules == nil || !q.Rules.valid(false) {
			return Result{}, resellerInvalid
		}
		for key := range q.Rules {
			if v.Defaults[key] == "never" {
				return Result{}, resellerInvalid
			}
		}
		rules := maps.Clone(q.Rules)
		if v.Active {
			// Locked exceptions are suspended, not editable. Saving a different
			// permission must not silently erase the operator's previous choice.
			for key, prior := range a.ResellerRules {
				if v.Defaults[key] == "never" {
					rules[key] = prior
				}
			}
			if maps.Equal(a.ResellerRules, rules) {
				return Result{Reseller: &v}, nil
			}
		}
		a.Reseller = &owner
		a.ResellerRules = rules
	default:
		return Result{}, invalid
	}
	a.ResellerVersion = token()
	if !a.validReseller() {
		return Result{}, invalid
	}
	if err = writeJSON(filepath.Join(configDir, a.Name+".json"), a); err != nil {
		return Result{}, err
	}
	t.storage.Store(&a)
	t.invalidateDelegation()
	s.signal()
	v, _ = s.reviewReseller(t)
	return Result{Reseller: &v}, nil
}

// Recheck configuration on every chunk and the live cPanel ownership at
// least once per second during a transfer. Sent bytes cannot be recalled.
type accountReader struct {
	source *os.File
	tenant *Tenant
	uid    uint32
	stamp  string
	next   time.Time
}

func (r *accountReader) Read(b []byte) (int, error) {
	r.tenant.mu.Lock()
	retired := r.tenant.retired
	r.tenant.mu.Unlock()
	if retired || r.tenant.grantStamp(r.uid) != r.stamp {
		return 0, denied
	}
	if now := time.Now(); !now.Before(r.next) {
		role := r.tenant.storageRepo().role(r.uid)
		if role == "" || (role == "Reseller") != (r.stamp != "") {
			return 0, denied
		}
		r.next = now.Add(time.Second)
	}
	return r.source.Read(b)
}

// Retire only access-specific staging files. Recovery points and undo
// journals have independent retention and are never touched here.
func (t *Tenant) expireGrantArtifacts(j Job) {
	var kinds []string
	switch j.Action {
	case "download", "downloadArchive", "downloadDatabase":
		kinds = []string{"download"}
	case "prepareMail":
		kinds = []string{"maildata", "mailplan"}
	case "previewFiles":
		kinds = []string{"payload", "plan"}
	}
	for _, kind := range kinds {
		err := os.Remove(filepath.Join(t.repo.Work, kind+"-"+j.ID))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Print("could not retire a revoked reseller export")
		}
	}
}
