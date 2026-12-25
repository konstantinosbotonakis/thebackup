package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

type Repository struct {
	historyOnly bool
	keyless     bool // Sign in with the empty password.
	guest       bool // An account asked for this work, not the administrator.
	Account
	Restic, Key, Work string
	Env               []string
}

type Point struct {
	MailRules                           routeFlags   `json:",omitzero"`
	LockDays                            int          `json:",omitempty"`
	MySQLUserIndex, PostgresUserIndex   bool         `json:",omitempty"`
	ExcludeJunk                         bool         `json:",omitempty"`
	Archive                             *archiveInfo `json:",omitempty"`
	MailboxIndex                        bool         `json:",omitempty"`
	ForwardIndex                        bool         `json:",omitempty"`
	SelectedDatabases, SkippedDatabases int          `json:",omitempty"`
	FTPIndex                            bool         `json:",omitempty"`
	RunID                               string       `json:",omitempty"`
	Original, Tree                      string       `json:",omitempty"`
	PlanID, Group                       string       `json:",omitempty"`
	Parts                               []string     `json:",omitempty"`
	Partial, Account                    bool         `json:",omitempty"`
	ID                                  string
	Time                                time.Time
	Files, Bytes, Added                 int64
}
type Node struct {
	Mode             uint32 `json:"mode"`
	Name, Type, Path string
	Size             int64
	Modified         time.Time `json:"mtime"`
}

var missing = refuse(http.StatusBadRequest, "item unavailable")
var tooLarge = errors.New("result too large")

func repository(a Account) (Repository, error) {
	r := Repository{Account: a, Restic: resticBin, Key: keyPath(a), Work: filepath.Join(dataDir, a.ID)}
	if err := os.MkdirAll(r.Work, 0700); err != nil {
		return r, err
	}
	if err := private(r.Work, true); err != nil {
		return r, err
	}
	return r.environment(configDir)
}

func (r Repository) environment(dir string) (Repository, error) {
	p := filepath.Join(dir, r.envFile())
	if err := private(p, false); errors.Is(err, os.ErrNotExist) {
		return r, nil
	} else if err != nil {
		return r, err
	}
	f, err := os.Open(p)
	if err != nil {
		return r, err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := s.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, _, ok := strings.Cut(line, "=")
		if !ok {
			return r, invalid
		}
		switch name {
		case "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_DEFAULT_REGION", "B2_ACCOUNT_ID", "B2_ACCOUNT_KEY", "AZURE_ACCOUNT_NAME", "AZURE_ACCOUNT_KEY", "GOOGLE_PROJECT_ID", "GOOGLE_APPLICATION_CREDENTIALS":
			r.Env = append(r.Env, line)
		default:
			return r, invalid
		}
	}
	return r, s.Err()
}

func (r Repository) run(ctx context.Context, dir string, out io.Writer, args ...string) error {
	return r.runInput(ctx, dir, nil, out, args...)
}
func (r Repository) runInput(ctx context.Context, dir string, in io.Reader, out io.Writer, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	args, policyErr := r.storageArgs(ctx, args)
	if policyErr != nil {
		return policyErr
	}
	if options := r.sshOptions(); options != nil {
		args = slices.Insert(slices.Clone(args), 1, options...)
	}
	// Check policy and capacity before opening a remote copy target. This
	// avoids both a second object listing and a long retry on a full or
	// unreachable destination. verifyIdentity only runs "cat config".
	if args[0] == "copy" && r.expectedID() != "" {
		if err := r.verifyIdentity(ctx); err != nil {
			return err
		}
	}
	key := r.Key
	if r.keyless {
		key, args = "", append(slices.Clone(args), "--insecure-no-password")
	}
	// Restic needs a chance to release its own repository lock on an
	// interrupt. Keep the process-group kill as a bounded fallback.
	run, force := context.WithCancel(context.WithoutCancel(ctx))
	defer force()
	cmd := exec.CommandContext(run, r.Restic, args...)
	cmd.Stdin = in
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=/root", "LANG=C", "GOMAXPROCS=2", "RESTIC_REPOSITORY=" + r.Repo, "RESTIC_PASSWORD_FILE=" + key, "RESTIC_CACHE_DIR=" + r.Work + "/cache", "TMPDIR=" + r.Work}, r.credentials()...)
	isolate(cmd)
	// A rejected path or a full staging disk can stop a consumer early.
	// Drain dump output so restic can release its shared lock before a
	// failed capture's private draft is discarded.
	var sink *dumpSink
	if args[0] == "dump" && out != nil {
		sink = &dumpSink{dst: out}
		out = sink
	}
	cmd.Stdout = out
	err := cmd.Start()
	if err == nil {
		stop := context.AfterFunc(ctx, func() {
			_ = cmd.Process.Signal(os.Interrupt)
			time.AfterFunc(5*time.Second, force)
		})
		err = cmd.Wait()
		stop()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if errors.Is(err, tooLarge) {
			return tooLarge
		}
		// Backends can include secrets or customer filenames in stderr.
		return fmt.Errorf("restic %s failed (%w)", args[0], err)
	}
	if sink != nil {
		return sink.err
	}
	return nil
}

type dumpSink struct {
	dst io.Writer
	err error
}

func (s *dumpSink) Write(p []byte) (int, error) {
	if s.err == nil {
		n, err := s.dst.Write(p)
		if err == nil && n != len(p) {
			err = io.ErrShortWrite
		}
		s.err = err
	}
	return len(p), nil
}

type bounded struct{ bytes.Buffer }

func (b *bounded) ReadFrom(reader io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{b}, reader)
}

func (b *bounded) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 32<<20 {
		return 0, tooLarge
	}
	return b.Buffer.Write(p)
}

func (r Repository) snapshots(ctx context.Context) ([]Point, error) {
	if r.expectedID() != "" {
		if err := r.verifyIdentity(ctx); err != nil {
			return nil, err
		}
	}
	return r.readPoints(ctx, false)
}
func (r Repository) readPoints(ctx context.Context, unlocked bool) ([]Point, error) {
	var buf bounded
	args := []string{"snapshots", "--json", "--host", r.ID, "--tag", "ready"}
	if unlocked {
		args = append(args, "--no-lock", "--no-cache")
	}
	if err := r.run(ctx, r.Work, &buf, args...); err != nil {
		return nil, err
	}
	return r.parsePoints(buf.Bytes())
}

func (r Repository) parsePoints(data []byte) ([]Point, error) {
	var raw []struct {
		ID, Hostname, Original, Tree string
		Time                         time.Time
		Tags                         []string
		Summary                      struct {
			Files int64 `json:"total_files_processed"`
			Bytes int64 `json:"total_bytes_processed"`
			Added int64 `json:"data_added_packed"`
		}
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	points := make([]Point, 0, len(raw))
	payloads := map[string]Point{}
	for _, p := range raw {
		if p.Hostname != r.ID || !digest.MatchString(p.ID) || !slices.Contains(p.Tags, "ready") {
			return nil, denied
		}
		if p.Original == "" {
			p.Original = p.ID
		}
		if !digest.MatchString(p.Original) || !digest.MatchString(p.Tree) {
			return nil, invalid
		}
		pt := Point{ID: p.ID, Original: p.Original, Tree: p.Tree, Time: p.Time, Files: p.Summary.Files, Bytes: p.Summary.Bytes, Added: p.Summary.Added}
		if err := pt.readTags(p.Tags); err != nil {
			return nil, err
		}
		if slices.Contains(p.Tags, archivePayload) {
			if pt.Archive == nil || pt.Files != 1 || pt.Bytes != pt.Archive.Bytes || pt.Account || pt.PlanID != "" || pt.RunID != "" {
				return nil, invalid
			}
			if _, ok := payloads[pt.Archive.Source]; ok {
				return nil, invalid
			}
			payloads[pt.Archive.Source] = pt
			continue
		}
		if pt.Archive != nil && pt.Archive.Source != pt.Original {
			return nil, invalid
		}
		points = append(points, pt)
	}
	for i := range points {
		a := points[i].Archive
		if a == nil {
			continue
		}
		if payload, ok := payloads[a.Source]; ok {
			if *payload.Archive != *a {
				return nil, invalid
			}
			a.Snapshot, a.Tree = payload.ID, payload.Tree
			points[i].Added += payload.Added
			delete(payloads, a.Source)
		}
	}
	sort.Slice(points, func(i, j int) bool {
		if points[i].Time.Equal(points[j].Time) {
			return points[i].ID < points[j].ID
		}
		return points[i].Time.After(points[j].Time)
	})
	return points, nil
}

// Only promote a snapshot after a clean exit. restic can create a partial
// snapshot when source files cannot be read (exit status 3).
func (r Repository) backup(ctx context.Context, dir string) error {
	st, err := os.Lstat(filepath.Join(dir, "homedir"))
	if err != nil || !st.IsDir() {
		return errors.New("missing account home in package")
	}
	return r.store(ctx, dir, "account")
}

func (r Repository) store(ctx context.Context, dir, kind string) error {
	return r.storePlan(ctx, dir, kind, BackupPlan{})
}

func (r Repository) capture(ctx context.Context, p BackupPlan, runID string, check func() error) error {
	if r.Directory != "" {
		if err := checkDirectory(r.Directory, r.Repo); err != nil {
			return err
		}
		return r.storeRun(ctx, r.Directory, "directory", p, runID)
	}
	if err := check(); err != nil {
		return err
	}
	var err error
	p.Scope, err = r.resolveDatabases(ctx, p.Scope, false)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(r.Work, "capture-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/scripts/pkgacct", p.Scope.pkgacctArgs(r.Name, tmp)...)
	isolate(cmd)
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("pkgacct failed (%w)", err)
	}
	dir := filepath.Join(tmp, "cpmove-"+r.Name)
	if err = private(tmp, true); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return errors.New("pkgacct did not produce a directory")
	}
	if err = check(); err != nil {
		return err
	}
	if p.ID == "" || p.Scope.has("account") {
		if st, e := os.Lstat(filepath.Join(dir, "homedir")); e != nil || !st.IsDir() {
			return errors.New("missing account home in package")
		}
	}
	if p.Scope.ExcludeJunk {
		if p.ID == "" || !p.Scope.valid(false) {
			return invalid
		}
		if err = r.filterMail(ctx, tmp, dir); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, lowSpace) {
				return lowSpace
			}
			return mailFilterFailed
		}
	}
	if err = p.Scope.stageSSL(dir); err != nil {
		return err
	}
	if err = r.stageMailboxes(ctx, dir, p); err != nil {
		return err
	}
	if err = r.stageMailRules(ctx, dir, p); err != nil {
		return err
	}
	if err = r.stageForwarders(ctx, dir, p); err != nil {
		return err
	}
	if err = r.stageDBUsers(ctx, dir, p); err != nil {
		return err
	}
	if err = r.stageFTP(ctx, dir, p); err != nil {
		return err
	}
	if p.Scope.includesDumps() {
		after, err := r.resolveDatabases(ctx, p.Scope, false)
		if err != nil {
			return err
		}
		if !p.Scope.equalSelection(after) {
			return databaseChanged
		}
		p.Scope = after
	}
	return r.storeChecked(ctx, dir, "account", p, runID, check)
}

func validPath(p string) bool {
	return fs.ValidPath(p) && p != "." && len(p) <= 4096 && !strings.ContainsAny(p, "\x00\r\n\\")
}

// safeName accepts every relative name that Linux allows. Old websites have
// names in other encodings, and one of them must not stop a whole recovery.
func safeName(p string) bool {
	return p != "" && p != "." && p != ".." && len(p) <= 4096 && !strings.Contains(p, "\x00") && !path.IsAbs(p) && path.Clean(p) == p && !strings.HasPrefix(p, "../")
}

// shownName is an unusual name as people can read it. It never opens a file.
func shownName(p string) string {
	p = strings.Map(func(r rune) rune {
		if r == '\\' || unicode.IsControl(r) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(p, string(utf8.RuneError)))
	return strings.ToValidUTF8(p[:min(len(p), 4096)], "")
}

func homePath(p string) bool { return p == "homedir" || strings.HasPrefix(p, "homedir/") }

func allowedPath(uid uint32, action, p string) bool {
	if uid == 0 && p == "" && action == "browse" {
		return true
	}
	if !validPath(p) {
		return false
	}
	if homePath(p) {
		return true
	}
	return uid == 0 && (action == "browse" || action == "download")
}

func (r Repository) browse(ctx context.Context, id, p string) (Node, []Node, error) {
	if !digest.MatchString(id) || (p != "" && !validPath(p)) {
		return Node{}, nil, invalid
	}
	var b bounded
	if err := r.run(ctx, r.Work, &b, "ls", "--json", id, "/"+p); err != nil {
		return Node{}, nil, err
	}
	var current Node
	if p == "" {
		current = Node{Type: "dir", Path: "/"}
	}
	var nodes []Node
	d := json.NewDecoder(&b)
	for {
		var n Node
		if err := d.Decode(&n); err == io.EOF {
			break
		} else if err != nil {
			return Node{}, nil, err
		}
		if n.Path == "/"+p {
			current = n
			continue
		}
		if single(n.Name) && path.Dir(n.Path) == "/"+p && n.Path == path.Join("/", p, n.Name) && validPath(strings.TrimPrefix(n.Path, "/")) {
			nodes = append(nodes, n)
		}
	}
	if current.Type != "dir" && current.Type != "file" {
		return Node{}, nil, missing
	}
	return current, nodes, nil
}

func (r Repository) export(ctx context.Context, id, p string, out *os.File) (Node, error) {
	node, _, err := r.browse(ctx, id, p)
	if err != nil {
		return Node{}, err
	}
	if err = r.run(ctx, r.Work, &guardedFile{file: out, guest: r.guest}, "dump", id, "/"+p); err != nil {
		return Node{}, err
	}
	info, err := out.Stat()
	if err != nil {
		return Node{}, err
	}
	if node.Type == "file" && info.Size() != node.Size {
		return Node{}, errors.New("incomplete export")
	}
	_, err = out.Seek(0, 0)
	return node, err
}

func (r Repository) recover(ctx context.Context, id string) (string, error) {
	if r.Directory != "" {
		return r.restoreTree(ctx, id, r.Name, false)
	}
	return r.restoreTree(ctx, id, "cpmove-"+r.Name, false)
}
func (r Repository) restoreTree(ctx context.Context, id, name string, requireAccount bool) (string, error) {
	pts, err := r.snapshots(ctx)
	if err != nil {
		return "", err
	}
	if !hasPoint(pts, id) {
		return "", missing
	}
	for _, p := range pts {
		if p.ID == id {
			if requireAccount && !p.Account {
				return "", errors.New("full account restore requires a complete account snapshot")
			}
			if p.Partial {
				name = "partial-" + r.Name
			}
			if requireAccount && p.Archive != nil {
				return r.exportArchive(ctx, p, p.Archive.Format)
			}
			if err := checkSpace(r.Work, p.Bytes); err != nil {
				return "", err
			}
		}
	}
	tmp, err := os.MkdirTemp(r.Work, "recovery-")
	if err != nil {
		return "", err
	}
	dest := filepath.Join(tmp, name)
	if err = r.run(ctx, r.Work, nil, "restore", "--verify", "--target", dest, id); err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	return dest, nil
}

func hasPoint(pts []Point, id string) bool {
	_, ok := findPoint(pts, id)
	return ok
}

func (r Repository) deliver(ctx context.Context, src *os.File, n Node, folder string) error {
	u, _, err := identify(r.Name)
	if err != nil || u != r.Identity {
		return denied
	}
	cmd := exec.CommandContext(ctx, binary, "extract", folder, n.Type, strings.TrimPrefix(n.Path, "/"))
	cmd.Dir = u.Home
	cmd.Env = []string{"HOME=" + u.Home}
	cmd.Stdin = src
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: u.UID, Gid: u.GID, Groups: []uint32{}}}
	isolate(cmd)
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 3 {
			return omitted
		}
		return errors.New("could not write recovery folder")
	}
	return nil
}

type Change struct {
	Path     string
	Modifier string
}

// Scope the comparison at the storage layer, so cPanel never receives
// the names or change counts of admin-only account metadata.
func (r Repository) compare(ctx context.Context, before, after string) ([]Change, error) {
	if !digest.MatchString(before) || !digest.MatchString(after) || before == after {
		return nil, invalid
	}
	var buf bounded
	suffix := ":/homedir"
	if r.Directory != "" {
		suffix = ""
	}
	if err := r.run(ctx, r.Work, &buf, "diff", "--json", before+suffix, after+suffix); err != nil {
		return nil, err
	}
	var changes []Change
	d := json.NewDecoder(&buf)
	for {
		var row struct {
			Change
			Type string `json:"message_type"`
		}
		if err := d.Decode(&row); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		if row.Type != "change" {
			continue
		}
		name := strings.TrimSuffix(row.Path, "/")
		if !strings.HasPrefix(name, "/") || !safeName("homedir"+name) {
			return nil, invalid
		}
		if !validPath("homedir" + name) {
			row.Path = shownName(row.Path)
		}
		changes = append(changes, row.Change)
	}
	return changes, nil
}
