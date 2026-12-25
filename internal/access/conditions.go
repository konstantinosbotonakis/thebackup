// Package access decides what customers and resellers may do, and what they
// have to accept first.
package access

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

const ConditionsFile = "restore-conditions"
const maxConditions = 24
const ConditionLifetime = 10 * time.Minute

var ConditionsChanged = refuse.New(http.StatusConflict, "Restore conditions changed or the review expired. Review the restore again.")
var StaleConditions = refuse.New(http.StatusConflict, "Another administrator changed the restore conditions. Reload them before saving.")
var InvalidCondition = refuse.New(http.StatusBadRequest, "Enter distinct plain text of 1 to 1,000 characters for each condition. The server allows up to 24 conditions.")

type RestoreCondition struct {
	ID, Text string
	Disabled bool
}
type ConditionPolicy struct {
	Revision string
	Items    []RestoreCondition
}

func (p ConditionPolicy) Valid() bool {
	if !system.Digest.MatchString(p.Revision) || p.Items == nil || len(p.Items) > maxConditions {
		return false
	}
	for i, item := range p.Items {
		s := item.Text
		if !system.Digest.MatchString(item.ID) || s == "" || strings.TrimSpace(s) != s || utf8.RuneCountInString(s) > 1000 || strings.IndexFunc(s, func(r rune) bool {
			return r == utf8.RuneError || r != '\n' && unicode.IsControl(r) || unicode.In(r, unicode.Cf)
		}) >= 0 {
			return false
		}
		for _, prev := range p.Items[:i] {
			if item.ID == prev.ID || strings.EqualFold(s, prev.Text) {
				return false
			}
		}
	}
	return true
}

func LoadConditions(dir string) (ConditionPolicy, error) {
	var p ConditionPolicy
	path := filepath.Join(dir, ConditionsFile)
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
	if system.ReadJSON(f, &p) != nil || !p.Valid() {
		return ConditionPolicy{}, refuse.Invalid
	}
	return p, nil
}

type ConditionView struct {
	ConditionPolicy
	ActiveVersion string
}

func (p ConditionPolicy) Active() []RestoreCondition {
	return slices.DeleteFunc(slices.Clone(p.Items), func(c RestoreCondition) bool { return c.Disabled })
}

// Disabled drafts and editor revisions never enter the user-facing review.
type ConditionReview struct {
	Ticket  string
	Expires time.Time
	Items   []RestoreCondition
}

func (c *ConditionReview) Error() string { return "Review and accept every restore condition." }

type ConditionAcceptance struct {
	Ticket   string
	Accepted []string
}
type ConditionTicket struct {
	UID     uint32
	Binding string
	Expires time.Time
}

func Restore(j job.Job) bool {
	return j.Action == "copy" || j.Action == "applyFiles" || strings.HasPrefix(j.Action, "restore") || strings.HasPrefix(j.Action, "undo")
}

// The separate, root-only disaster recovery command has no panel
// session. Show the exact text with an account and source-specific digest.
func CheckOfflineConditions(r storage.Repository, id, accepted string, show bool) error {
	p, err := LoadConditions(system.ConfigDir)
	if err != nil {
		return err
	}
	items := p.Active()
	if len(items) == 0 {
		if accepted != "" {
			return ConditionsChanged
		}
		return nil
	}
	version := system.ReviewDigest([]any{"restore-missing", r.ID, r.Identity, r.Repo, id, items})
	if accepted == version {
		return nil
	}
	if show {
		if err = json.NewEncoder(os.Stdout).Encode(struct {
			Account, Point string
			Items          []RestoreCondition
			Approval       string
		}{r.Name, id, items, version}); err != nil {
			return err
		}
		return errors.New("Review each condition. To accept all, append --accept-conditions followed by the Approval value.")
	}
	return ConditionsChanged
}
