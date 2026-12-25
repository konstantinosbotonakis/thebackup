package groups

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

var MissingAttribute = errors.New("account information unavailable")

type AccountRule struct {
	Version string       `json:",omitempty"`
	Linked  *GroupFilter `json:"-"`
	Field   string
	Exclude bool
	Values  []string
	re      *regexp.Regexp
	limit   int64
}

// A group requires every row. Each row accepts any of its alternatives.
type GroupFilter struct {
	Status string
	All    bool
	Rows   [][]AccountRule
}

type Member struct {
	Identity account.Identity `json:"-"`
	New      bool             `json:",omitempty"`
	Name     string
	account.Details
	Tags []string
}

func (f *GroupFilter) Prepare() error { return f.Bind(nil) }
func (f *GroupFilter) Bind(library []SavedFilter) error {
	if f.Status != "active" && f.Status != "suspended" && f.Status != "any" || f.All != (len(f.Rows) == 0) {
		return refuse.Invalid
	}
	if f.All {
		f.Rows = nil
	}
	count := 0
	f.Rows = slices.Clone(f.Rows)
	for n, row := range f.Rows {
		row = slices.Clone(row)
		f.Rows[n] = row
		count += len(row)
		if len(row) == 0 || count > 64 {
			return refuse.Invalid
		}
		for i := range row {
			r := &row[i]
			if len(r.Values) == 0 {
				return refuse.Invalid
			}
			r.Linked = nil
			if r.Field == "saved" {
				if len(r.Values) != 1 || !system.Digest.MatchString(r.Values[0]) || !system.Digest.MatchString(r.Version) {
					return refuse.Invalid
				}
				idx := slices.IndexFunc(library, func(f SavedFilter) bool { return f.ID == r.Values[0] && f.Version == r.Version })
				if idx < 0 {
					return FilterChanged
				}
				r.Linked = &library[idx].Filter
				continue
			}
			if r.Version != "" {
				return refuse.Invalid
			}
			if r.Field == "regex" {
				if len(r.Values) != 1 || len(r.Values[0]) > 256 || strings.TrimSpace(r.Values[0]) == "" {
					return refuse.Invalid
				}
				re, err := regexp.Compile(r.Values[0])
				if err != nil {
					return refuse.Invalid
				}
				r.re = re
				continue
			}
			if !plan.ValidLabels(r.Values) {
				return refuse.Invalid
			}
			v := r.Values[0]
			switch r.Field {
			case "account", "owner":
				for _, name := range r.Values {
					if !system.Username.MatchString(name) {
						return refuse.Invalid
					}
				}
			case "domain", "package", "tag":
			case "range":
				if len(r.Values) != 1 || len(v) != 3 || v[1] != '-' || v[0] > v[2] || (v[0] < 'a' || v[2] > 'z') && (v[0] < '0' || v[2] > '9') {
					return refuse.Invalid
				}
			case "disk", "inodes":
				n, err := strconv.ParseInt(v, 10, 64)
				if len(r.Values) != 1 || err != nil || n < 1 || n > 1<<52 {
					return refuse.Invalid
				}
				r.limit = n
			default:
				return refuse.Invalid
			}
		}
	}
	return nil
}

type AccountUsage struct {
	Bytes  *int64 `json:"bytes_used"`
	Inodes *int64 `json:"inodes_used"`
}

func (r AccountRule) matches(m Member, usage func() AccountUsage) (bool, error) {
	var matched bool
	switch r.Field {
	case "saved":
		if r.Linked == nil {
			return false, FilterChanged
		}
		ok, err := r.Linked.Matches(m, usage)
		if err != nil {
			return false, err
		}
		matched = ok
	case "account":
		matched = slices.Contains(r.Values, m.Name)
	case "owner":
		matched = slices.Contains(r.Values, m.Owner)
	case "domain":
		if m.Domain == "" {
			return false, MissingAttribute
		}
		matched = slices.ContainsFunc(r.Values, func(d string) bool { return strings.EqualFold(d, m.Domain) })
	case "package":
		if m.Package == "" {
			return false, MissingAttribute
		}
		matched = slices.Contains(r.Values, m.Package)
	case "tag":
		matched = slices.ContainsFunc(r.Values, func(v string) bool { return slices.Contains(m.Tags, v) })
	case "range":
		matched = m.Name[0] >= r.Values[0][0] && m.Name[0] <= r.Values[0][2]
	case "regex":
		matched = r.re.MatchString(m.Name)
	case "disk", "inodes":
		q := usage()
		n := q.Bytes
		if r.Field == "inodes" {
			n = q.Inodes
		}
		// cPanel also returns zero when reporting is disabled. Never treat
		// that as evidence an account is small enough.
		if n == nil || *n <= 0 {
			return false, MissingAttribute
		}
		matched = *n <= r.limit
	default:
		return false, refuse.Invalid
	}
	return matched != r.Exclude, nil
}

func (f GroupFilter) Matches(m Member, usage func() AccountUsage) (bool, error) {
	if m.Name == "" || m.Owner == "" {
		return false, MissingAttribute
	}
	if f.Status == "active" && m.Suspended || f.Status == "suspended" && !m.Suspended {
		return false, nil
	}
	if len(f.Rows) == 0 {
		return f.All, nil
	}
	var unknown error
	for _, row := range f.Rows {
		var uncertain error
		any := false
		for _, r := range row {
			ok, err := r.matches(m, usage)
			if err != nil {
				uncertain = err
				continue
			}
			if ok {
				any = true
				break
			}
		}
		if !any {
			if uncertain == nil {
				return false, nil
			}
			unknown = uncertain
		}
	}
	return unknown == nil, unknown
}
