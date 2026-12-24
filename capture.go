package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// These are cpmove paths, never shell arguments supplied by the panel.
// A missing requested component fails the capture before promotion.
var componentPaths = map[string][]string{
	"mysqlUsers": {mysqlIndexName}, "postgresUsers": {postgresIndexName},
	"mysql":                  {"mysql", "mysql.sql", "mysql-timestamps"},
	"postgres":               {"psql", "pgsql", "psql.sql", "pgsql.sql"},
	"dns":                    {"dnszones"},
	"cron":                   {"cron"},
	"forwarders":             {forwardIndexName},
	string(defaultAddresses): {defaultAddresses.file()}, string(globalFilters): {globalFilters.file()}, string(mailboxFilters): {mailboxFilters.file()},
	"mailboxes": {mailboxIndexName},
	"ftp":       {"proftpdpasswd", "proftpd", "ftppasswd", "ftpquota", ftpIndexName},
	"ssl":       {"ssl", "sslkeys", "sslcerts", "apache_tls", "sslhosts"},
	"settings":  {"cp", "userdata", "quota", "homedir_paths", "locale"},
}

func (s CaptureScope) pkgacctArgs(name, dir string) []string {
	args := []string{"--incremental"}
	if s.includesDumps() {
		args = append(args, "--dbbackup=all")
	}
	if len(s.Parts) > 0 && !s.has("account") {
		if !s.has("home") && !s.has("mail") && !s.has("ssl") {
			args = append(args, "--skiphomedir")
		} else if !s.has("home") {
			args = append(args, "--skippublichtml")
		}
		for _, opt := range [][2]string{{"mail", "--skipmail"}, {"mysql", "--skipmysql"}, {"postgres", "--skippgsql"}, {"dns", "--skipdnszones"}, {"cron", "--skipcron"}, {"ftp", "--skipftpusers"}, {"ssl", "--skipssl"}} {
			if !s.has(opt[0]) {
				args = append(args, opt[1])
			}
		}
	}
	return append(args, name, dir)
}

// Some pkgacct versions put the SSL store only in homedir. In a scoped
// package without home access, keep that store outside the browsable mail
// tree. This runs only inside the private, disposable pkgacct staging area.
func (s CaptureScope) stageSSL(root string) error {
	if !s.has("ssl") || s.has("home") {
		return nil
	}
	if err := checkSource(root, "homedir/ssl", false); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	dest := filepath.Join(root, "ssl")
	if _, err := os.Lstat(dest); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(filepath.Join(root, "homedir", "ssl"), dest)
}

// Refuse symlink traversal in a selected path. For a live directory the
// caller must also control each ancestor, just as at enrolment.
func checkSource(root, relative string, directory bool) error {
	p := root
	for _, part := range strings.Split(relative, "/") {
		p = filepath.Join(p, part)
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !st.IsDir() && !st.Mode().IsRegular() {
			return denied
		}
		if directory && st.IsDir() && (st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0) {
			return denied
		}
	}
	return nil
}

func (s CaptureScope) sources(root string) ([]string, error) {
	if s.has("account") || s.has("directory") && len(s.Include) == 0 {
		return []string{"."}, nil
	}
	var paths []string
	for _, part := range s.Parts {
		if f := s.dumpSelection(databaseEngine(part)); f != nil {
			files, err := f.files(root, databaseEngine(part))
			if err != nil {
				return nil, err
			}
			paths = append(paths, files...)
			continue
		}
		switch part {
		case "mysql", "postgres":
			// Database-only jobs must never fall back to a native directory
			// containing grant scripts or dumps outside the verified inventory.
			return nil, databaseUnavailable
		case "home", "directory":
			prefix := ""
			if part == "home" {
				prefix = "homedir"
			}
			if len(s.Include) == 0 {
				paths = append(paths, prefix)
			}
			for _, p := range s.Include {
				paths = append(paths, filepath.Join(prefix, p))
			}
		case "mail":
			if !s.has("home") || len(s.Include) > 0 {
				paths = append(paths, "homedir/mail")
			}
			if err := checkSource(root, "homedir/mail", false); err != nil {
				return nil, err
			}
		default:
			found := false
			if part == "ssl" && s.has("home") {
				if err := checkSource(root, "homedir/ssl", false); err == nil {
					if len(s.Include) > 0 {
						paths = append(paths, "homedir/ssl")
					}
					found = true
				} else if !errors.Is(err, os.ErrNotExist) {
					return nil, err
				}
			}
			for _, p := range componentPaths[part] {
				if _, err := os.Lstat(filepath.Join(root, p)); errors.Is(err, os.ErrNotExist) {
					continue
				} else if err != nil {
					return nil, err
				}
				paths = append(paths, p)
				found = true
			}
			if !found {
				return nil, errors.New("requested cPanel component is absent: " + part)
			}
		}
	}
	if len(paths) == 0 {
		return nil, invalid
	}
	for i, p := range paths {
		if err := checkSource(root, p, s.has("directory")); err != nil {
			return nil, err
		}
		paths[i] = "./" + p
	}
	return paths, nil
}

func (p BackupPlan) backupArgs(dir, kind, id string) ([]string, error) {
	args := []string{"backup", "--quiet", "--json", "--host", id, "--tag", kind, "--one-file-system"}
	if !p.Scope.Format.valid() || kind == "configuration" && p.Scope.Format != "" {
		return nil, invalid
	}
	if p.ID == "" {
		if p.Scope.filteredDB() {
			return nil, invalid
		}
		return append(args, "."), nil
	}
	if !digest.MatchString(p.ID) || !p.Scope.valid(kind == "directory") {
		return nil, invalid
	}
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	paths, err := p.Scope.sources(base)
	if err != nil {
		return nil, err
	}
	args = append(args, "--tag", p.tag())
	if kind == "account" {
		base = filepath.Join(base, "homedir")
	}
	escape := strings.NewReplacer("\\", "\\\\", "?", "\\?", "[", "\\[", "*", "\\*")
	prefix := escape.Replace(base) + "/"
	if p.Scope.has("home") && !p.Scope.has("mail") {
		args = append(args, "--exclude", prefix+"mail")
	}
	for _, pattern := range p.Scope.Exclude {
		args = append(args, "--exclude", prefix+pattern)
	}
	return append(append(args, "--"), paths...), nil
}

func (r Repository) storePlan(ctx context.Context, dir, kind string, p BackupPlan) error {
	return r.storeRun(ctx, dir, kind, p, "")
}
func (r Repository) storeRun(ctx context.Context, dir, kind string, p BackupPlan, runID string) error {
	// Mail filtering requires the private, disposable pkgacct stage.
	if p.Scope.ExcludeJunk {
		return invalid
	}
	return r.storeChecked(ctx, dir, kind, p, runID, nil)
}

func (r Repository) storeChecked(ctx context.Context, dir, kind string, p BackupPlan, runID string, check func() error) (result error) {
	args, err := p.backupArgs(dir, kind, r.ID)
	if err != nil {
		return err
	}
	if p.LockDays > 0 {
		args = slices.Insert(args, 1, "--tag", "tb-lock:"+strconv.Itoa(p.LockDays))
	}
	if runID != "" {
		if !digest.MatchString(runID) {
			return invalid
		}
		args = slices.Insert(args, 1, "--tag", "tb-run:"+runID)
	}
	if p.Scope.ExcludeJunk {
		args = slices.Insert(args, 1, "--tag", mailFilterTag)
	}
	if p.Scope.filteredDB() {
		args = slices.Insert(args, 1, "--tag", p.Scope.dbTag())
	}
	if kind == "account" {
		for _, index := range [][2]string{{"mysqlUsers", mysqlIndexName}, {"postgresUsers", postgresIndexName}, {"forwarders", forwardIndexName}, {string(defaultAddresses), defaultAddresses.file()}, {string(globalFilters), globalFilters.file()}, {string(mailboxFilters), mailboxFilters.file()}, {"ftp", ftpIndexName}, {"mailboxes", mailboxIndexName}} {
			if p.ID != "" && !p.Scope.has("account") && !p.Scope.has(index[0]) {
				continue
			}
			info, e := os.Lstat(filepath.Join(dir, index[1]))
			if e == nil && info.Mode().IsRegular() {
				args = slices.Insert(args, 1, "--tag", "tb-"+index[0]+":1")
			} else if e != nil && !errors.Is(e, os.ErrNotExist) {
				return e
			}
		}
	}
	var draft string
	if p.Scope.Format != "" {
		draft = "tb-build:" + token()
		args = slices.Insert(args, 1, "--tag", draft)
		defer func() {
			if draft != "" {
				result = errors.Join(result, r.discardArchiveDraft(ctx, draft))
			}
		}()
	}
	var b bounded
	if err = r.run(ctx, dir, &b, args...); err != nil {
		return err
	}
	var summary struct {
		ID    string `json:"snapshot_id"`
		Files int64  `json:"total_files_processed"`
		Bytes int64  `json:"total_bytes_processed"`
	}
	if err = json.Unmarshal(b.Bytes(), &summary); err != nil || !digest.MatchString(summary.ID) {
		return errors.New("backup did not produce a snapshot")
	}
	if p.ID != "" && summary.Files == 0 {
		return errors.New("selection produced no files")
	}
	if p.Scope.includesDumps() {
		if err = r.verifyDBSelection(ctx, summary.ID, p.Scope); err != nil {
			return err
		}
	}
	// A vault point must pass a full data read before we advertise it
	// as a recovery source. A failed check leaves it outside the catalogue.
	if kind == "configuration" {
		if err = r.run(ctx, r.Work, nil, "check", "--read-data"); err != nil {
			return err
		}
	}
	promote := []string{"tag", "--add", "ready"}
	if p.Scope.Format != "" {
		pt := Point{ID: summary.ID, Files: summary.Files, Bytes: summary.Bytes}
		tags := []string{kind}
		if p.ID != "" {
			tags = append(tags, p.tag())
		}
		if err = pt.readTags(tags); err != nil {
			return err
		}
		archive, err := r.storeArchive(ctx, pt, p.Scope.Format, draft)
		if err != nil {
			return err
		}
		promote = append(promote, "--remove", draft, "--add", archive.tag(), archive.Snapshot)
	}
	if check != nil {
		if err = check(); err != nil {
			return err
		}
	}
	// A failed tag operation can have an ambiguous outcome. Never
	// discard an object after publication has started.
	draft = ""
	if err = r.run(ctx, r.Work, nil, append(promote, summary.ID)...); err != nil {
		return errors.Join(publicationUnknown, err)
	}
	return nil
}

func (pt *Point) readTags(tags []string) error {
	for _, tag := range tags {
		if v, ok := strings.CutPrefix(tag, "tb-archive:"); ok {
			if pt.Archive != nil {
				return invalid
			}
			a, err := parseArchive(v)
			if err != nil {
				return err
			}
			pt.Archive = a
		}
		if value, ok := strings.CutPrefix(tag, "tb-db:"); ok {
			count, skipped, ok := strings.Cut(value, ":")
			a, e1 := strconv.Atoi(count)
			b, e2 := strconv.Atoi(skipped)
			if !ok || e1 != nil || e2 != nil || a < 1 || b < 0 || pt.SelectedDatabases != 0 {
				return invalid
			}
			pt.SelectedDatabases, pt.SkippedDatabases = a, b
		}
		if days, ok := strings.CutPrefix(tag, "tb-lock:"); ok {
			n, err := strconv.Atoi(days)
			if err != nil || n < 1 || n > 36500 || strconv.Itoa(n) != days || pt.LockDays != 0 {
				return invalid
			}
			pt.LockDays = n
		}
		if id, ok := strings.CutPrefix(tag, "tb-run:"); ok {
			if !digest.MatchString(id) || pt.RunID != "" {
				return invalid
			}
			pt.RunID = id
		}
		if !strings.HasPrefix(tag, "tb-job:") {
			continue
		}
		fields := strings.Split(tag, ":")
		if len(fields) != 5 || pt.PlanID != "" || !digest.MatchString(fields[1]) || !digest.MatchString(fields[2]) || fields[4] != "all" && fields[4] != "filtered" {
			return invalid
		}
		pt.PlanID = fields[1]
		pt.Group = fields[1] + ":" + fields[2]
		pt.Parts = strings.Split(fields[3], "+")
		directory := slices.Contains(tags, "directory")
		if !(CaptureScope{Parts: pt.Parts}).valid(directory) {
			return invalid
		}
		pt.Partial = fields[4] == "filtered" || !directory && !slices.Contains(pt.Parts, "account")
	}
	if pt.Archive != nil && pt.PlanID == "" {
		pt.Group = BackupPlan{Scope: CaptureScope{Format: pt.Archive.Format}}.group()
	}
	pt.Account = slices.Contains(tags, "account") && !pt.Partial
	pt.ExcludeJunk = slices.Contains(tags, mailFilterTag)
	if pt.ExcludeJunk && (!pt.Partial || !slices.Contains(tags, "account") || !pt.supports("mail")) {
		return invalid
	}
	if pt.SelectedDatabases > 0 && (!pt.Partial || !slices.Contains(pt.Parts, "mysql") && !slices.Contains(pt.Parts, "postgres")) {
		return invalid
	}
	pt.MailboxIndex = slices.Contains(tags, "tb-mailboxes:1") && slices.Contains(tags, "account") && pt.supports("mailboxes")
	for _, k := range routeKinds {
		pt.MailRules.set(k, slices.Contains(tags, "tb-"+string(k)+":1") && slices.Contains(tags, "account") && pt.supports(string(k)))
	}
	pt.ForwardIndex = slices.Contains(tags, "tb-forwarders:1") && slices.Contains(tags, "account") && pt.supports("forwarders")
	pt.MySQLUserIndex = slices.Contains(tags, "tb-mysqlUsers:1") && slices.Contains(tags, "account") && pt.supports("mysqlUsers")
	pt.PostgresUserIndex = slices.Contains(tags, "tb-postgresUsers:1") && slices.Contains(tags, "account") && pt.supports("postgresUsers")
	pt.FTPIndex = slices.Contains(tags, "tb-ftp:1") && slices.Contains(tags, "account") && pt.supports("ftp")
	return nil
}
