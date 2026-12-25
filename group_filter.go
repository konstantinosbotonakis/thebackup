package main

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var groupChanged = refuse(http.StatusConflict, "the group job or its matching accounts changed. Review the current selection")
var missingAttribute = errors.New("account information unavailable")

type AccountRule struct {
	Version string `json:",omitempty"`
	linked  *GroupFilter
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

type groupMember struct {
	identity Identity
	New      bool `json:",omitempty"`
	Name     string
	accountDetails
	Tags []string
}

func validLabels(values []string) bool {
	for _, v := range values {
		if v == "" || len(v) > 128 || !utf8.ValidString(v) || strings.TrimSpace(v) != v || strings.IndexFunc(v, unicode.IsControl) >= 0 || strings.Contains(v, ",") {
			return false
		}
	}
	return true
}

func (f *GroupFilter) prepare() error { return f.bind(nil) }
func (f *GroupFilter) bind(library []savedFilter) error {
	if f.Status != "active" && f.Status != "suspended" && f.Status != "any" || f.All != (len(f.Rows) == 0) {
		return invalid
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
			return invalid
		}
		for i := range row {
			r := &row[i]
			if len(r.Values) == 0 {
				return invalid
			}
			r.linked = nil
			if r.Field == "saved" {
				if len(r.Values) != 1 || !digest.MatchString(r.Values[0]) || !digest.MatchString(r.Version) {
					return invalid
				}
				idx := slices.IndexFunc(library, func(f savedFilter) bool { return f.ID == r.Values[0] && f.Version == r.Version })
				if idx < 0 {
					return filterChanged
				}
				r.linked = &library[idx].Filter
				continue
			}
			if r.Version != "" {
				return invalid
			}
			if r.Field == "regex" {
				if len(r.Values) != 1 || len(r.Values[0]) > 256 || strings.TrimSpace(r.Values[0]) == "" {
					return invalid
				}
				re, err := regexp.Compile(r.Values[0])
				if err != nil {
					return invalid
				}
				r.re = re
				continue
			}
			if !validLabels(r.Values) {
				return invalid
			}
			v := r.Values[0]
			switch r.Field {
			case "account", "owner":
				for _, name := range r.Values {
					if !username.MatchString(name) {
						return invalid
					}
				}
			case "domain", "package", "tag":
			case "range":
				if len(r.Values) != 1 || len(v) != 3 || v[1] != '-' || v[0] > v[2] || (v[0] < 'a' || v[2] > 'z') && (v[0] < '0' || v[2] > '9') {
					return invalid
				}
			case "disk", "inodes":
				n, err := strconv.ParseInt(v, 10, 64)
				if len(r.Values) != 1 || err != nil || n < 1 || n > 1<<52 {
					return invalid
				}
				r.limit = n
			default:
				return invalid
			}
		}
	}
	return nil
}

type accountUsage struct {
	Bytes  *int64 `json:"bytes_used"`
	Inodes *int64 `json:"inodes_used"`
}

func (r AccountRule) matches(m groupMember, usage func() accountUsage) (bool, error) {
	var matched bool
	switch r.Field {
	case "saved":
		if r.linked == nil {
			return false, filterChanged
		}
		ok, err := r.linked.matches(m, usage)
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
			return false, missingAttribute
		}
		matched = slices.ContainsFunc(r.Values, func(d string) bool { return strings.EqualFold(d, m.Domain) })
	case "package":
		if m.Package == "" {
			return false, missingAttribute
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
			return false, missingAttribute
		}
		matched = *n <= r.limit
	default:
		return false, invalid
	}
	return matched != r.Exclude, nil
}

func (f GroupFilter) matches(m groupMember, usage func() accountUsage) (bool, error) {
	if m.Name == "" || m.Owner == "" {
		return false, missingAttribute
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

func (t *Tenant) matchGroup(ctx context.Context, f GroupFilter) (groupMember, bool, error) {
	return f.evaluate(ctx, t.repo.Name, t)
}

func (f GroupFilter) evaluate(ctx context.Context, name string, t *Tenant) (groupMember, bool, error) {
	m, usage, err := sampleAccount(ctx, name, t)
	if err != nil || usage == nil {
		return m, false, err
	}
	match, err := f.matches(m, usage)
	return m, match, err
}

func sampleAccount(ctx context.Context, name string, t *Tenant) (groupMember, func() accountUsage, error) {
	if t != nil && (t.repo.Directory != "" || t.repo.Held != nil || t.view().Off) {
		return groupMember{}, nil, nil
	}
	who, details, err := accountMetadata(name)
	if err != nil || t != nil && who != t.repo.Identity {
		return groupMember{Name: name, New: t == nil}, nil, missingAttribute
	}
	if t == nil && details.Suspended {
		return groupMember{}, nil, nil
	}
	m := groupMember{identity: who, Name: name, accountDetails: details, New: t == nil}
	if t != nil {
		m.Tags = t.view().Tags
	}
	a := Account{Identity: who}
	var usage accountUsage
	loaded := false
	return m, func() accountUsage {
		if !loaded {
			loaded = true
			read, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := a.uapi(read, "Quota", "get_local_quota_info", nil, &usage); err != nil {
				usage = accountUsage{}
			}
		}
		return usage
	}, nil
}
