package access

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// A reseller must be explicitly bound to each account. Server rules never
// enrol a customer or silently follow a transfer to another owner.
const ResellerFile = "reseller-defaults"

var ResellerChanged = refuse.New(http.StatusConflict, "The owner or permissions changed. Review access again.")
var ResellerInvalid = refuse.New(http.StatusBadRequest, "Check the permissions and the current account owner.")

type ResellerPolicy struct {
	Revision string
	Defaults account.ResellerRules
}
type ResellerAccess struct {
	ResellerPolicy
	Owner, GrantedTo, Approval string
	Active, OnDemand           bool
	Overrides                  account.ResellerRules
	Effective                  map[string]bool
}

func LoadResellerPolicy(dir string) (ResellerPolicy, error) {
	var p ResellerPolicy
	path := filepath.Join(dir, ResellerFile)
	if err := system.Private(path, false); errors.Is(err, os.ErrNotExist) {
		return p, nil
	} else if err != nil {
		return p, err
	}
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	if system.ReadJSON(f, &p) != nil || !system.Digest.MatchString(p.Revision) || p.Defaults == nil || !p.Defaults.Valid(true) {
		return ResellerPolicy{}, refuse.Invalid
	}
	return p, nil
}
func (p ResellerPolicy) EnrollmentApproval(account, owner account.Identity) string {
	return system.ReviewDigest([]any{account, owner, p.Revision})
}

func (p ResellerPolicy) Allows(overrides account.ResellerRules, key string, onDemand bool) bool {
	if !slices.Contains(account.ResellerKeys, key) {
		return false
	}
	if (key == "mysqlReplace" || key == "postgresReplace") && !p.Allows(overrides, strings.TrimSuffix(key, "Replace")+"Restore", onDemand) {
		return false
	}
	if key == "mailRestrictions" && !p.Allows(overrides, "mailboxes", onDemand) {
		return false
	}
	if (key == "copy" || key == "download" || key == "original") && !p.Allows(overrides, "browse", onDemand) {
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

func (p ResellerPolicy) Rights(a account.Account, onDemand bool) map[string]bool {
	capabilities := make(map[string]bool, len(account.ResellerKeys))
	for _, key := range account.ResellerKeys {
		capabilities[key] = p.Allows(a.ResellerRules, key, onDemand)
	}
	return capabilities
}
