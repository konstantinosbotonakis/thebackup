package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// Refuse symlink traversal in a selected path. For a live directory the
// caller must also control each ancestor, just as at enrolment.
func CheckSource(root, relative string, directory bool) error {
	p := root
	for _, part := range strings.Split(relative, "/") {
		p = filepath.Join(p, part)
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !st.IsDir() && !st.Mode().IsRegular() {
			return refuse.Denied
		}
		if directory && st.IsDir() && (st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0) {
			return refuse.Denied
		}
	}
	return nil
}

func Sources(s plan.CaptureScope, root string) ([]string, error) {
	if s.Has("account") || s.Has("directory") && len(s.Include) == 0 {
		return []string{"."}, nil
	}
	var paths []string
	for _, part := range s.Parts {
		if f := s.DumpSelection(plan.DatabaseEngine(part)); f != nil {
			files, err := f.Files(root, plan.DatabaseEngine(part))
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
			return nil, plan.DatabaseUnavailable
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
			if !s.Has("home") || len(s.Include) > 0 {
				paths = append(paths, "homedir/mail")
			}
			if err := CheckSource(root, "homedir/mail", false); err != nil {
				return nil, err
			}
		default:
			found := false
			if part == "ssl" && s.Has("home") {
				if err := CheckSource(root, "homedir/ssl", false); err == nil {
					if len(s.Include) > 0 {
						paths = append(paths, "homedir/ssl")
					}
					found = true
				} else if !errors.Is(err, os.ErrNotExist) {
					return nil, err
				}
			}
			for _, p := range plan.ComponentPaths[part] {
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
		return nil, refuse.Invalid
	}
	for i, p := range paths {
		if err := CheckSource(root, p, s.Has("directory")); err != nil {
			return nil, err
		}
		paths[i] = "./" + p
	}
	return paths, nil
}

func backupArgs(p plan.BackupPlan, dir, kind, id string) ([]string, error) {
	args := []string{"backup", "--quiet", "--json", "--host", id, "--tag", kind, "--one-file-system"}
	if !p.Scope.Format.Valid() || kind == "configuration" && p.Scope.Format != "" {
		return nil, refuse.Invalid
	}
	if p.ID == "" {
		if p.Scope.FilteredDB() {
			return nil, refuse.Invalid
		}
		return append(args, "."), nil
	}
	if !system.Digest.MatchString(p.ID) || !p.Scope.Valid(kind == "directory") {
		return nil, refuse.Invalid
	}
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	paths, err := Sources(p.Scope, base)
	if err != nil {
		return nil, err
	}
	args = append(args, "--tag", p.Tag())
	if kind == "account" {
		base = filepath.Join(base, "homedir")
	}
	escape := strings.NewReplacer("\\", "\\\\", "?", "\\?", "[", "\\[", "*", "\\*")
	prefix := escape.Replace(base) + "/"
	if p.Scope.Has("home") && !p.Scope.Has("mail") {
		args = append(args, "--exclude", prefix+"mail")
	}
	for _, pattern := range p.Scope.Exclude {
		args = append(args, "--exclude", prefix+pattern)
	}
	return append(append(args, "--"), paths...), nil
}

func (r Repository) StorePlan(ctx context.Context, dir, kind string, p plan.BackupPlan) error {
	return r.StoreRun(ctx, dir, kind, p, "")
}
func (r Repository) StoreRun(ctx context.Context, dir, kind string, p plan.BackupPlan, runID string) error {
	// Mail filtering requires the private, disposable pkgacct stage.
	if p.Scope.ExcludeJunk {
		return refuse.Invalid
	}
	return r.StoreChecked(ctx, dir, kind, p, runID, nil)
}

func (r Repository) StoreChecked(ctx context.Context, dir, kind string, p plan.BackupPlan, runID string, check func() error) (result error) {
	args, err := backupArgs(p, dir, kind, r.ID)
	if err != nil {
		return err
	}
	if p.LockDays > 0 {
		args = slices.Insert(args, 1, "--tag", "tb-lock:"+strconv.Itoa(p.LockDays))
	}
	if runID != "" {
		if !system.Digest.MatchString(runID) {
			return refuse.Invalid
		}
		args = slices.Insert(args, 1, "--tag", "tb-run:"+runID)
	}
	if p.Scope.ExcludeJunk {
		args = slices.Insert(args, 1, "--tag", MailFilterTag)
	}
	if p.Scope.FilteredDB() {
		args = slices.Insert(args, 1, "--tag", p.Scope.DBTag())
	}
	if kind == "account" {
		for _, index := range [][2]string{{"mysqlUsers", plan.MySQLIndexName}, {"postgresUsers", plan.PostgresIndexName}, {"forwarders", plan.ForwardIndexName}, {string(plan.DefaultAddresses), plan.DefaultAddresses.File()}, {string(plan.GlobalFilters), plan.GlobalFilters.File()}, {string(plan.MailboxFilters), plan.MailboxFilters.File()}, {"ftp", plan.FTPIndexName}, {"mailboxes", plan.MailboxIndexName}} {
			if p.ID != "" && !p.Scope.Has("account") && !p.Scope.Has(index[0]) {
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
	// Until it is published, a backup carries a mark of its own. If anything
	// fails, exactly the objects with this mark go away again.
	draft := "tb-build:" + system.Token()
	args = slices.Insert(args, 1, "--tag", draft)
	defer func() {
		if draft != "" {
			result = errors.Join(result, r.discardDraft(ctx, draft))
		}
	}()
	var b system.Bounded
	if err = r.Run(ctx, dir, &b, args...); err != nil {
		return err
	}
	var summary struct {
		ID    string `json:"snapshot_id"`
		Files int64  `json:"total_files_processed"`
		Bytes int64  `json:"total_bytes_processed"`
	}
	if err = json.Unmarshal(b.Bytes(), &summary); err != nil || !system.Digest.MatchString(summary.ID) {
		return errors.New("backup did not produce a snapshot")
	}
	if p.ID != "" && summary.Files == 0 {
		return errors.New("selection produced no files")
	}
	if p.Scope.IncludesDumps() {
		if err = r.verifyDBSelection(ctx, summary.ID, p.Scope); err != nil {
			return err
		}
	}
	// A vault point must pass a full data read before we advertise it
	// as a recovery source. A failed check leaves it outside the catalogue.
	if kind == "configuration" {
		if err = r.Run(ctx, r.Work, nil, "check", "--read-data"); err != nil {
			return err
		}
	}
	promote := []string{"tag", "--json", "--add", "ready", "--remove", draft}
	parts := 1
	if p.Scope.Format != "" {
		pt := Point{ID: summary.ID, Files: summary.Files, Bytes: summary.Bytes}
		tags := []string{kind}
		if p.ID != "" {
			tags = append(tags, p.Tag())
		}
		if err = pt.ReadTags(tags); err != nil {
			return err
		}
		archive, err := r.storeArchive(ctx, pt, p.Scope.Format, draft)
		if err != nil {
			return err
		}
		promote = append(promote, "--add", archive.Tag(), archive.Snapshot)
		parts++
	}
	if check != nil {
		if err = check(); err != nil {
			return err
		}
	}
	// A failed tag operation can have an ambiguous outcome. Never
	// discard an object after publication has started.
	draft = ""
	var marked system.Bounded
	if err = r.Run(ctx, r.Work, &marked, append(promote, summary.ID)...); err == nil && changedSnapshots(marked.Bytes()) != parts {
		err = errors.New("restic tag left a backup unmarked")
	}
	if err != nil {
		return errors.Join(refuse.PublicationUnknown, err)
	}
	return nil
}

// changedSnapshots reads how many marks "restic tag" really set. It also ends
// without an error when it could not save them, for example on a full disk.
func changedSnapshots(output []byte) int {
	dec := json.NewDecoder(bytes.NewReader(output))
	for {
		var row struct {
			Type  string `json:"message_type"`
			Count int    `json:"changed_snapshots"`
		}
		if dec.Decode(&row) != nil {
			return 0
		}
		if row.Type == "summary" {
			return row.Count
		}
	}
}

func (pt *Point) ReadTags(tags []string) error {
	for _, tag := range tags {
		if v, ok := strings.CutPrefix(tag, "tb-archive:"); ok {
			if pt.Archive != nil {
				return refuse.Invalid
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
				return refuse.Invalid
			}
			pt.SelectedDatabases, pt.SkippedDatabases = a, b
		}
		if days, ok := strings.CutPrefix(tag, "tb-lock:"); ok {
			n, err := strconv.Atoi(days)
			if err != nil || n < 1 || n > 36500 || strconv.Itoa(n) != days || pt.LockDays != 0 {
				return refuse.Invalid
			}
			pt.LockDays = n
		}
		if id, ok := strings.CutPrefix(tag, "tb-run:"); ok {
			if !system.Digest.MatchString(id) || pt.RunID != "" {
				return refuse.Invalid
			}
			pt.RunID = id
		}
		if !strings.HasPrefix(tag, "tb-job:") {
			continue
		}
		fields := strings.Split(tag, ":")
		if len(fields) != 5 || pt.PlanID != "" || !system.Digest.MatchString(fields[1]) || !system.Digest.MatchString(fields[2]) || fields[4] != "all" && fields[4] != "filtered" {
			return refuse.Invalid
		}
		pt.PlanID = fields[1]
		pt.Group = fields[1] + ":" + fields[2]
		pt.Parts = strings.Split(fields[3], "+")
		directory := slices.Contains(tags, "directory")
		if !(plan.CaptureScope{Parts: pt.Parts}).Valid(directory) {
			return refuse.Invalid
		}
		pt.Partial = fields[4] == "filtered" || !directory && !slices.Contains(pt.Parts, "account")
	}
	if pt.Archive != nil && pt.PlanID == "" {
		pt.Group = plan.BackupPlan{Scope: plan.CaptureScope{Format: pt.Archive.Format}}.Group()
	}
	pt.Account = slices.Contains(tags, "account") && !pt.Partial
	pt.ExcludeJunk = slices.Contains(tags, MailFilterTag)
	if pt.ExcludeJunk && (!pt.Partial || !slices.Contains(tags, "account") || !pt.Supports("mail")) {
		return refuse.Invalid
	}
	if pt.SelectedDatabases > 0 && (!pt.Partial || !slices.Contains(pt.Parts, "mysql") && !slices.Contains(pt.Parts, "postgres")) {
		return refuse.Invalid
	}
	pt.MailboxIndex = slices.Contains(tags, "tb-mailboxes:1") && slices.Contains(tags, "account") && pt.Supports("mailboxes")
	for _, k := range plan.RouteKinds {
		pt.MailRules.Set(k, slices.Contains(tags, "tb-"+string(k)+":1") && slices.Contains(tags, "account") && pt.Supports(string(k)))
	}
	pt.ForwardIndex = slices.Contains(tags, "tb-forwarders:1") && slices.Contains(tags, "account") && pt.Supports("forwarders")
	pt.MySQLUserIndex = slices.Contains(tags, "tb-mysqlUsers:1") && slices.Contains(tags, "account") && pt.Supports("mysqlUsers")
	pt.PostgresUserIndex = slices.Contains(tags, "tb-postgresUsers:1") && slices.Contains(tags, "account") && pt.Supports("postgresUsers")
	pt.FTPIndex = slices.Contains(tags, "tb-ftp:1") && slices.Contains(tags, "account") && pt.Supports("ftp")
	return nil
}
