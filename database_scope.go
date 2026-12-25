package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

type databaseEngine string

const (
	mysqlEngine    databaseEngine = "mysql"
	postgresEngine databaseEngine = "postgres"
)

var databaseEngines = []databaseEngine{mysqlEngine, postgresEngine}
var databaseUnavailable = refuse(http.StatusBadRequest, "cPanel could not confirm the databases on this account")
var databaseChanged = refuse(http.StatusBadRequest, "the selected databases changed. Refresh the list and review this job")
var databaseEmpty = refuse(http.StatusBadRequest, "the filter leaves no eligible databases for a selected engine")
var databaseDumpMissing = errors.New("a selected database dump is missing, ambiguous or incomplete")
var databaseIdentifier = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_-]{0,63}$")

func (e databaseEngine) module() string {
	switch e {
	case mysqlEngine:
		return "Mysql"
	case postgresEngine:
		return "Postgresql"
	}
	return ""
}
func (e databaseEngine) validName(name string) bool {
	if !databaseIdentifier.MatchString(name) {
		return false
	}
	n := strings.ToLower(name)
	switch e {
	case mysqlEngine:
		return n != "sys" && n != "mysql" && n != "performance_schema" && n != "information_schema"
	case postgresEngine:
		return len(name) <= 63 && n != "postgres" && n != "template0" && n != "template1"
	}
	return false
}

type databaseInfo struct {
	Name  string
	Bytes *int64
}

// The control panel's account assignment, not a username prefix, is the
// authority on ownership. User and grant details do not enter the panel.
func (a Account) databases(ctx context.Context, e databaseEngine) ([]databaseInfo, error) {
	if e.module() == "" || a.Directory != "" {
		return nil, invalid
	}
	var rows []struct {
		Database string
		Size     json.Number `json:"disk_usage"`
	}
	if err := a.uapi(ctx, e.module(), "list_databases", nil, &rows); err != nil || rows == nil {
		return nil, databaseUnavailable
	}
	out := make([]databaseInfo, 0, len(rows))
	seen := map[string]bool{}
	for _, row := range rows {
		folded := strings.ToLower(row.Database)
		if !e.validName(row.Database) || seen[folded] {
			return nil, databaseUnavailable
		}
		seen[folded] = true
		db := databaseInfo{Name: row.Database}
		if row.Size != "" {
			size, err := row.Size.Int64()
			if err != nil || size < 0 {
				return nil, databaseUnavailable
			}
			db.Bytes = &size
		}
		out = append(out, db)
	}
	slices.SortFunc(out, func(a, b databaseInfo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

type DatabaseFilter struct {
	Mode   string
	Names  []string `json:",omitempty"`
	MaxMiB int64
	// Resolved only for this execution. Never save a previous run's choice.
	selected []string
	skipped  int
}

func (f *DatabaseFilter) normalized() *DatabaseFilter {
	if f == nil {
		return nil
	}
	return &DatabaseFilter{Mode: f.Mode, Names: normalized(f.Names), MaxMiB: f.MaxMiB}
}

func (s CaptureScope) filter(e databaseEngine) *DatabaseFilter {
	switch e {
	case mysqlEngine:
		return s.MySQL
	case postgresEngine:
		return s.Postgres
	}
	return nil
}

func (s CaptureScope) dumpSelection(e databaseEngine) *DatabaseFilter {
	if filter := s.filter(e); filter != nil {
		return filter
	}
	return s.ownedDumps[e]
}
func (s CaptureScope) includesDumps() bool { return s.has("mysql") || s.has("postgres") }

func (s CaptureScope) filteredDB() bool { return s.MySQL != nil || s.Postgres != nil }

func (f *DatabaseFilter) valid(e databaseEngine) bool {
	if f.MaxMiB < 0 || f.MaxMiB > 1<<40 {
		return false
	}
	switch f.Mode {
	case "all":
		return f.MaxMiB > 0 && len(f.Names) == 0
	case "only", "except":
		if len(f.Names) == 0 {
			return false
		}
	default:
		return false
	}
	for _, name := range f.Names {
		if !e.validName(name) {
			return false
		}
	}
	return true
}

func (f *DatabaseFilter) resolve(rows []databaseInfo, validateNames bool) error {
	names := make(map[string]bool, len(f.Names))
	for _, name := range f.Names {
		names[name] = true
	}
	var selected []string
	for _, db := range rows {
		match := names[db.Name]
		delete(names, db.Name)
		if f.Mode == "only" && !match || f.Mode == "except" && match {
			continue
		}
		if f.MaxMiB > 0 {
			if db.Bytes == nil {
				return databaseUnavailable
			}
			if *db.Bytes > f.MaxMiB<<20 {
				continue
			}
		}
		selected = append(selected, db.Name)
	}
	if len(names) > 0 && (validateNames || f.Mode == "only") {
		return databaseChanged
	}
	if len(selected) == 0 {
		return databaseEmpty
	}
	f.selected = normalized(selected)
	f.skipped = len(rows) - len(selected)
	return nil
}

// Always resolve into a fresh scope. A scheduled job and the editor can be
// looking at the same in-memory policy.
func (a Account) resolveDatabases(ctx context.Context, s CaptureScope, validateNames bool) (CaptureScope, error) {
	if !s.filteredDB() && (validateNames || !s.includesDumps()) {
		return s, nil
	}
	if !s.valid(a.Directory != "") {
		return s, invalid
	}
	s.MySQL, s.Postgres = s.MySQL.normalized(), s.Postgres.normalized()
	s.ownedDumps = make(map[databaseEngine]*DatabaseFilter)
	for _, e := range databaseEngines {
		f := s.filter(e)
		if f == nil {
			if validateNames || !s.has(string(e)) {
				continue
			}
			f = &DatabaseFilter{Mode: "all"}
			s.ownedDumps[e] = f
		}
		rows, err := a.databases(ctx, e)
		if err != nil {
			return s, err
		}
		if err = f.resolve(rows, validateNames); err != nil {
			return s, err
		}
	}
	return s, nil
}

func (s CaptureScope) equalSelection(other CaptureScope) bool {
	for _, e := range databaseEngines {
		a, b := s.dumpSelection(e), other.dumpSelection(e)
		if (a == nil) != (b == nil) || a != nil && !slices.Equal(a.selected, b.selected) {
			return false
		}
	}
	return true
}

func (e databaseEngine) roots() []string {
	if e == mysqlEngine {
		return []string{"mysql"}
	}
	return []string{"psql", "pgsql"}
}

func (e databaseEngine) suffixes() []string {
	if e == mysqlEngine {
		return []string{".sql", ".sql.gz"}
	}
	return []string{".tar", ".tar.gz"}
}

func (e databaseEngine) dumpName(p string) string {
	dir, file, ok := strings.Cut(p, "/")
	if !ok || !slices.Contains(e.roots(), dir) {
		return ""
	}
	for _, suffix := range e.suffixes() {
		if name, ok := strings.CutSuffix(file, suffix); ok && e.validName(name) {
			return name
		}
	}
	return ""
}

func checkDatabaseDump(file string, e databaseEngine) error {
	f, err := os.Open(file)
	if err != nil {
		return databaseDumpMissing
	}
	defer f.Close()
	var reader io.Reader = f
	if strings.HasSuffix(file, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return databaseDumpMissing
		}
		defer gz.Close()
		reader = gz
	}
	if e == postgresEngine {
		tr := tar.NewReader(reader)
		h, err := tr.Next()
		if err != nil || h.Typeflag != tar.TypeReg || h.Name != "toc.dat" {
			return databaseDumpMissing
		}
		var magic [5]byte
		if _, err = io.ReadFull(tr, magic[:]); err != nil || string(magic[:]) != "PGDMP" {
			return databaseDumpMissing
		}
		// Check later archive members too. A valid TOC alone does not mean
		// the dump finished writing table data.
		for {
			h, err = tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil || h.Typeflag != tar.TypeReg || !validPath(h.Name) {
				return databaseDumpMissing
			}
		}
	} else {
		var first [1]byte
		if _, err := io.ReadFull(reader, first[:]); err != nil || first[0] == 0 {
			return databaseDumpMissing
		}
	}
	// Reading just the gzip header would accept a truncated stream.
	if reader != f {
		if _, err := io.Copy(io.Discard, reader); err != nil {
			return databaseDumpMissing
		}
	}
	return nil
}

// An allowlist of complete, regular dump files only. Never include a
// database directory or account-wide grants for a filtered engine.
func (f *DatabaseFilter) files(root string, e databaseEngine) ([]string, error) {
	if len(f.selected) == 0 {
		return nil, databaseEmpty
	}
	var files []string
	for _, dir := range e.roots() {
		st, err := os.Lstat(filepath.Join(root, dir))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !st.IsDir() {
			return nil, databaseDumpMissing
		}
		for _, name := range f.selected {
			if !e.validName(name) {
				return nil, invalid
			}
			for _, ext := range e.suffixes() {
				rel := dir + "/" + name + ext
				file := filepath.Join(root, rel)
				st, err = os.Lstat(file)
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Sys().(*syscall.Stat_t).Nlink != 1 {
					return nil, databaseDumpMissing
				}
				if err = checkDatabaseDump(file, e); err != nil {
					return nil, err
				}
				files = append(files, rel)
			}
		}
	}
	if !f.matches(files, e) {
		return nil, databaseDumpMissing
	}
	return files, nil
}

func (f *DatabaseFilter) matches(paths []string, e databaseEngine) bool {
	if len(paths) != len(f.selected) {
		return false
	}
	names := make([]string, 0, len(paths))
	for _, p := range paths {
		names = append(names, e.dumpName(p))
	}
	slices.Sort(names)
	return slices.Equal(names, f.selected)
}

func (s CaptureScope) dbCounts() (int, int) {
	var selected, skipped int
	for _, e := range databaseEngines {
		if f := s.filter(e); f != nil {
			selected += len(f.selected)
			skipped += f.skipped
		}
	}
	return selected, skipped
}

func (r Repository) verifyDBSelection(ctx context.Context, id string, s CaptureScope) error {
	for _, e := range databaseEngines {
		f := s.dumpSelection(e)
		if f == nil {
			continue
		}
		args := []string{"ls", "--json", "--recursive", id}
		for _, name := range componentPaths[string(e)] {
			args = append(args, "/"+name)
		}
		var listing bounded
		if err := r.run(ctx, r.Work, &listing, args...); err != nil {
			return err
		}
		dec := json.NewDecoder(&listing)
		var paths []string
		for {
			var n Node
			if err := dec.Decode(&n); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return databaseDumpMissing
			}
			if n.Type == "" && n.Path == "" {
				continue
			}
			p := strings.TrimPrefix(n.Path, "/")
			if n.Type == "dir" && slices.Contains(e.roots(), p) {
				continue
			}
			if n.Type != "file" || n.Size <= 0 {
				return databaseDumpMissing
			}
			paths = append(paths, p)
		}
		if !f.matches(paths, e) {
			return databaseDumpMissing
		}
	}
	return nil
}

func (s CaptureScope) dbTag() string {
	count, skipped := s.dbCounts()
	return "tb-db:" + strconv.Itoa(count) + ":" + strconv.Itoa(skipped)
}

// Named selections are local to the account. Copy only if both cPanel
// prefixes are known and the target inventory confirms every mapping.
func (a Account) databasePrefix(ctx context.Context, e databaseEngine) (string, error) {
	var limits struct{ Prefix string }
	if err := a.uapi(ctx, e.module(), "get_restrictions", nil, &limits); err != nil || !dbPrefix.MatchString(limits.Prefix) || !strings.HasPrefix(a.Name, strings.TrimSuffix(limits.Prefix, "_")) {
		return "", databaseUnavailable
	}
	return limits.Prefix, nil
}

func (a Account) copyDatabaseRules(ctx context.Context, target Account, s CaptureScope) (CaptureScope, error) {
	s.MySQL, s.Postgres = s.MySQL.normalized(), s.Postgres.normalized()
	for _, e := range databaseEngines {
		f := s.filter(e)
		if f == nil || len(f.Names) == 0 {
			continue
		}
		from, err := a.databasePrefix(ctx, e)
		if err != nil {
			return s, err
		}
		to, err := target.databasePrefix(ctx, e)
		if err != nil {
			return s, err
		}
		for i, name := range f.Names {
			suffix, ok := strings.CutPrefix(name, from)
			if !ok || suffix == "" || !e.validName(to+suffix) {
				return s, databaseChanged
			}
			f.Names[i] = to + suffix
		}
	}
	_, err := target.resolveDatabases(ctx, s, true)
	return s, err
}
