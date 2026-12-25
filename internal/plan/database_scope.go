package plan

import (
	"archive/tar"
	"compress/gzip"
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

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type DatabaseEngine string

const (
	MySQLEngine    DatabaseEngine = "mysql"
	PostgresEngine DatabaseEngine = "postgres"
)

var DatabaseEngines = []DatabaseEngine{MySQLEngine, PostgresEngine}
var DatabaseUnavailable = refuse.New(http.StatusBadRequest, "cPanel could not confirm the databases on this account")
var DatabaseChanged = refuse.New(http.StatusBadRequest, "the selected databases changed. Refresh the list and review this job")
var DatabaseEmpty = refuse.New(http.StatusBadRequest, "the filter leaves no eligible databases for a selected engine")
var DatabaseDumpMissing = errors.New("a selected database dump is missing, ambiguous or incomplete")
var DatabaseIdentifier = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_-]{0,63}$")

func (e DatabaseEngine) Module() string {
	switch e {
	case MySQLEngine:
		return "Mysql"
	case PostgresEngine:
		return "Postgresql"
	}
	return ""
}
func (e DatabaseEngine) ValidName(name string) bool {
	if !DatabaseIdentifier.MatchString(name) {
		return false
	}
	n := strings.ToLower(name)
	switch e {
	case MySQLEngine:
		return n != "sys" && n != "mysql" && n != "performance_schema" && n != "information_schema"
	case PostgresEngine:
		return len(name) <= 63 && n != "postgres" && n != "template0" && n != "template1"
	}
	return false
}

type DatabaseInfo struct {
	Name  string
	Bytes *int64
}

type DatabaseFilter struct {
	Mode   string
	Names  []string `json:",omitempty"`
	MaxMiB int64
	// Resolved only for this execution. Never save a previous run's choice.
	Selected []string `json:"-"`
	Skipped  int      `json:"-"`
}

func (f *DatabaseFilter) Normalized() *DatabaseFilter {
	if f == nil {
		return nil
	}
	return &DatabaseFilter{Mode: f.Mode, Names: Normalized(f.Names), MaxMiB: f.MaxMiB}
}

func (s CaptureScope) Filter(e DatabaseEngine) *DatabaseFilter {
	switch e {
	case MySQLEngine:
		return s.MySQL
	case PostgresEngine:
		return s.Postgres
	}
	return nil
}

func (s CaptureScope) DumpSelection(e DatabaseEngine) *DatabaseFilter {
	if filter := s.Filter(e); filter != nil {
		return filter
	}
	return s.OwnedDumps[e]
}
func (s CaptureScope) IncludesDumps() bool { return s.Has("mysql") || s.Has("postgres") }

// NoDatabases tells that a job for databases only has nothing to save.
func (s CaptureScope) NoDatabases() bool {
	for _, part := range s.Parts {
		if f := s.DumpSelection(DatabaseEngine(part)); f == nil || len(f.Selected) > 0 {
			return false
		}
	}
	return len(s.Parts) > 0
}

func (s CaptureScope) FilteredDB() bool { return s.MySQL != nil || s.Postgres != nil }

func (f *DatabaseFilter) valid(e DatabaseEngine) bool {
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
		if !e.ValidName(name) {
			return false
		}
	}
	return true
}

// everything stands for a job without rules. An account without databases is
// complete then, and the job still has to save the rest of it.
func (f *DatabaseFilter) everything() bool { return f.Mode == "all" && f.MaxMiB == 0 }

func (f *DatabaseFilter) Resolve(rows []DatabaseInfo, validateNames bool) error {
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
				return DatabaseUnavailable
			}
			if *db.Bytes > f.MaxMiB<<20 {
				continue
			}
		}
		selected = append(selected, db.Name)
	}
	if len(names) > 0 && (validateNames || f.Mode == "only") {
		return DatabaseChanged
	}
	if len(selected) == 0 && !f.everything() {
		return DatabaseEmpty
	}
	f.Selected = Normalized(selected)
	f.Skipped = len(rows) - len(selected)
	return nil
}

func (s CaptureScope) EqualSelection(other CaptureScope) bool {
	for _, e := range DatabaseEngines {
		a, b := s.DumpSelection(e), other.DumpSelection(e)
		if (a == nil) != (b == nil) || a != nil && !slices.Equal(a.Selected, b.Selected) {
			return false
		}
	}
	return true
}

func (e DatabaseEngine) Roots() []string {
	if e == MySQLEngine {
		return []string{"mysql"}
	}
	return []string{"psql", "pgsql"}
}

func (e DatabaseEngine) suffixes() []string {
	if e == MySQLEngine {
		return []string{".sql", ".sql.gz"}
	}
	return []string{".tar", ".tar.gz"}
}

func (e DatabaseEngine) DumpName(p string) string {
	dir, file, ok := strings.Cut(p, "/")
	if !ok || !slices.Contains(e.Roots(), dir) {
		return ""
	}
	for _, suffix := range e.suffixes() {
		if name, ok := strings.CutSuffix(file, suffix); ok && e.ValidName(name) {
			return name
		}
	}
	return ""
}

func checkDatabaseDump(file string, e DatabaseEngine) error {
	f, err := os.Open(file)
	if err != nil {
		return DatabaseDumpMissing
	}
	defer f.Close()
	var reader io.Reader = f
	if strings.HasSuffix(file, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return DatabaseDumpMissing
		}
		defer gz.Close()
		reader = gz
	}
	if e == PostgresEngine {
		tr := tar.NewReader(reader)
		h, err := tr.Next()
		if err != nil || h.Typeflag != tar.TypeReg || h.Name != "toc.dat" {
			return DatabaseDumpMissing
		}
		var magic [5]byte
		if _, err = io.ReadFull(tr, magic[:]); err != nil || string(magic[:]) != "PGDMP" {
			return DatabaseDumpMissing
		}
		// Check later archive members too. A valid TOC alone does not mean
		// the dump finished writing table data.
		for {
			h, err = tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil || h.Typeflag != tar.TypeReg || !system.ValidPath(h.Name) {
				return DatabaseDumpMissing
			}
		}
	} else {
		var first [1]byte
		if _, err := io.ReadFull(reader, first[:]); err != nil || first[0] == 0 {
			return DatabaseDumpMissing
		}
	}
	// Reading just the gzip header would accept a truncated stream.
	if reader != f {
		if _, err := io.Copy(io.Discard, reader); err != nil {
			return DatabaseDumpMissing
		}
	}
	return nil
}

// noDumps makes sure that cPanel packed no database either when it listed none.
func noDumps(root string, e DatabaseEngine) error {
	for _, dir := range e.Roots() {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return DatabaseDumpMissing
		}
		if slices.ContainsFunc(entries, func(d os.DirEntry) bool { return e.DumpName(dir+"/"+d.Name()) != "" }) {
			return DatabaseDumpMissing
		}
	}
	return nil
}

// An allowlist of complete, regular dump files only. Never include a
// database directory or account-wide grants for a filtered engine.
func (f *DatabaseFilter) Files(root string, e DatabaseEngine) ([]string, error) {
	if len(f.Selected) == 0 {
		if !f.everything() {
			return nil, DatabaseEmpty
		}
		return nil, noDumps(root, e)
	}
	var files []string
	for _, dir := range e.Roots() {
		st, err := os.Lstat(filepath.Join(root, dir))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !st.IsDir() {
			return nil, DatabaseDumpMissing
		}
		for _, name := range f.Selected {
			if !e.ValidName(name) {
				return nil, refuse.Invalid
			}
			for _, ext := range e.suffixes() {
				rel := dir + "/" + name + ext
				file := filepath.Join(root, rel)
				st, err = os.Lstat(file)
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Sys().(*syscall.Stat_t).Nlink != 1 {
					return nil, DatabaseDumpMissing
				}
				if err = checkDatabaseDump(file, e); err != nil {
					return nil, err
				}
				files = append(files, rel)
			}
		}
	}
	if !f.Matches(files, e) {
		return nil, DatabaseDumpMissing
	}
	return files, nil
}

func (f *DatabaseFilter) Matches(paths []string, e DatabaseEngine) bool {
	if len(paths) != len(f.Selected) {
		return false
	}
	names := make([]string, 0, len(paths))
	for _, p := range paths {
		names = append(names, e.DumpName(p))
	}
	slices.Sort(names)
	return slices.Equal(names, f.Selected)
}

func (s CaptureScope) dbCounts() (int, int) {
	var selected, skipped int
	for _, e := range DatabaseEngines {
		if f := s.Filter(e); f != nil {
			selected += len(f.Selected)
			skipped += f.Skipped
		}
	}
	return selected, skipped
}

func (s CaptureScope) DBTag() string {
	count, skipped := s.dbCounts()
	return "tb-db:" + strconv.Itoa(count) + ":" + strconv.Itoa(skipped)
}
