package account

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
)

// The control panel's account assignment, not a username prefix, is the
// authority on ownership. User and grant details do not enter the panel.
func (a Account) Databases(ctx context.Context, e plan.DatabaseEngine) ([]plan.DatabaseInfo, error) {
	if e.Module() == "" || a.Directory != "" {
		return nil, refuse.Invalid
	}
	var rows []struct {
		Database string
		Size     json.Number `json:"disk_usage"`
	}
	if err := a.UAPI(ctx, e.Module(), "list_databases", nil, &rows); err != nil || rows == nil {
		return nil, plan.DatabaseUnavailable
	}
	out := make([]plan.DatabaseInfo, 0, len(rows))
	seen := map[string]bool{}
	for _, row := range rows {
		folded := strings.ToLower(row.Database)
		if !e.ValidName(row.Database) || seen[folded] {
			return nil, plan.DatabaseUnavailable
		}
		seen[folded] = true
		db := plan.DatabaseInfo{Name: row.Database}
		if row.Size != "" {
			size, err := row.Size.Int64()
			if err != nil || size < 0 {
				return nil, plan.DatabaseUnavailable
			}
			db.Bytes = &size
		}
		out = append(out, db)
	}
	slices.SortFunc(out, func(a, b plan.DatabaseInfo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func listed(rows []plan.DatabaseInfo) func(string) bool {
	return func(name string) bool {
		return slices.ContainsFunc(rows, func(d plan.DatabaseInfo) bool { return d.Name == name })
	}
}

// PresentDatabase asks cPanel what it calls a database of a saved backup now.
func (a Account) PresentDatabase(ctx context.Context, e plan.DatabaseEngine, name string) (string, error) {
	if len(a.Former) == 0 {
		return name, nil
	}
	rows, err := a.Databases(ctx, e)
	return a.Present(name, listed(rows)), err
}

// Always resolve into a fresh scope. A scheduled job and the editor can be
// looking at the same in-memory policy.
func (a Account) ResolveDatabases(ctx context.Context, s plan.CaptureScope, validateNames bool) (plan.CaptureScope, error) {
	if !s.FilteredDB() && (validateNames || !s.IncludesDumps()) {
		return s, nil
	}
	if !s.Valid(a.Directory != "") {
		return s, refuse.Invalid
	}
	s.MySQL, s.Postgres = s.MySQL.Normalized(), s.Postgres.Normalized()
	s.OwnedDumps = make(map[plan.DatabaseEngine]*plan.DatabaseFilter)
	for _, e := range plan.DatabaseEngines {
		f := s.Filter(e)
		if f == nil {
			if validateNames || !s.Has(string(e)) {
				continue
			}
			f = &plan.DatabaseFilter{Mode: "all"}
			s.OwnedDumps[e] = f
		}
		rows, err := a.Databases(ctx, e)
		if err != nil {
			return s, err
		}
		for i, name := range f.Names {
			f.Names[i] = a.Present(name, listed(rows))
		}
		f.Names = plan.Normalized(f.Names)
		if err = f.Resolve(rows, validateNames); err != nil {
			return s, err
		}
	}
	if !validateNames && s.NoDatabases() {
		return s, plan.DatabaseEmpty
	}
	return s, nil
}

// Named selections are local to the account. Copy only if both cPanel
// prefixes are known and the target inventory confirms every mapping.
func (a Account) DatabasePrefix(ctx context.Context, e plan.DatabaseEngine) (string, error) {
	var limits struct{ Prefix string }
	if err := a.UAPI(ctx, e.Module(), "get_restrictions", nil, &limits); err != nil || !DBPrefix.MatchString(limits.Prefix) || !strings.HasPrefix(a.Name, strings.TrimSuffix(limits.Prefix, "_")) {
		return "", plan.DatabaseUnavailable
	}
	return limits.Prefix, nil
}

func (a Account) CopyDatabaseRules(ctx context.Context, target Account, s plan.CaptureScope) (plan.CaptureScope, error) {
	s.MySQL, s.Postgres = s.MySQL.Normalized(), s.Postgres.Normalized()
	for _, e := range plan.DatabaseEngines {
		f := s.Filter(e)
		if f == nil || len(f.Names) == 0 {
			continue
		}
		from, err := a.DatabasePrefix(ctx, e)
		if err != nil {
			return s, err
		}
		to, err := target.DatabasePrefix(ctx, e)
		if err != nil {
			return s, err
		}
		for i, name := range f.Names {
			suffix, ok := strings.CutPrefix(name, from)
			if !ok || suffix == "" || !e.ValidName(to+suffix) {
				return s, plan.DatabaseChanged
			}
			f.Names[i] = to + suffix
		}
	}
	_, err := target.ResolveDatabases(ctx, s, true)
	return s, err
}
