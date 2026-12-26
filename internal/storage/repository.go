package storage

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type Repository struct {
	HistoryOnly bool `json:"-"`
	Keyless     bool `json:"-"` // Sign in with the empty password.
	Guest       bool `json:"-"` // An account asked for this work, not the administrator.
	account.Account
	Restic, Key, Work string
	Env               []string
}

type Point struct {
	MailRules                           plan.RouteFlags `json:",omitzero"`
	LockDays                            int             `json:",omitempty"`
	MySQLUserIndex, PostgresUserIndex   bool            `json:",omitempty"`
	ExcludeJunk                         bool            `json:",omitempty"`
	Archive                             *ArchiveInfo    `json:",omitempty"`
	MailboxIndex                        bool            `json:",omitempty"`
	ForwardIndex                        bool            `json:",omitempty"`
	SelectedDatabases, SkippedDatabases int             `json:",omitempty"`
	FTPIndex                            bool            `json:",omitempty"`
	RunID                               string          `json:",omitempty"`
	Original, Tree                      string          `json:",omitempty"`
	PlanID, Group                       string          `json:",omitempty"`
	Parts                               []string        `json:",omitempty"`
	Partial, Account                    bool            `json:",omitempty"`
	ID                                  string
	Time                                time.Time
	Files, Bytes, Added                 int64
}
type Node struct {
	Mode             uint32 `json:"mode"`
	Name, Type, Path string
	Size             int64
	Modified         time.Time `json:"mtime"`
	// The name is not valid text. Restic can only bring back its whole folder.
	WholeFolder bool `json:",omitempty"`
	Web         bool `json:"-"` // It belonged to the group of the web server.
}

// WebGroup is the group of the web server on cPanel. It had another number on
// older systems.
const WebGroup = "nobody"

func For(a account.Account) (Repository, error) {
	r := Repository{Account: a, Restic: system.ResticBin, Key: account.KeyPath(a), Work: filepath.Join(system.DataDir, a.ID)}
	if err := os.MkdirAll(r.Work, 0700); err != nil {
		return r, err
	}
	if err := system.Private(r.Work, true); err != nil {
		return r, err
	}
	return r.Environment(system.ConfigDir)
}

func (r Repository) Environment(dir string) (Repository, error) {
	p := filepath.Join(dir, r.EnvFile())
	if err := system.Private(p, false); errors.Is(err, os.ErrNotExist) {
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
			return r, refuse.Invalid
		}
		switch name {
		case "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_DEFAULT_REGION", "B2_ACCOUNT_ID", "B2_ACCOUNT_KEY", "AZURE_ACCOUNT_NAME", "AZURE_ACCOUNT_KEY", "GOOGLE_PROJECT_ID", "GOOGLE_APPLICATION_CREDENTIALS":
			r.Env = append(r.Env, line)
		default:
			return r, refuse.Invalid
		}
	}
	return r, s.Err()
}

func (r Repository) Run(ctx context.Context, dir string, out io.Writer, args ...string) error {
	return r.runInput(ctx, dir, nil, out, args...)
}
func (r Repository) runInput(ctx context.Context, dir string, in io.Reader, out io.Writer, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	args, policyErr := r.StorageArgs(ctx, args)
	if policyErr != nil {
		return policyErr
	}
	if options := r.sshOptions(); options != nil {
		args = slices.Insert(slices.Clone(args), 1, options...)
	}
	// Check policy and capacity before opening a remote copy target. This
	// avoids both a second object listing and a long retry on a full or
	// unreachable destination. verifyIdentity only runs "cat config".
	if args[0] == "copy" && r.ExpectedID() != "" {
		if err := r.VerifyIdentity(ctx); err != nil {
			return err
		}
	}
	err := r.start(ctx, dir, in, out, args)
	if err == nil {
		r.findKey(ctx)
		return nil
	}
	// The lock comes first, so nothing was read, written or printed yet.
	if in != nil || !isLocked(err) {
		return err
	}
	if err = r.clearDeadLocks(ctx, args); err != nil {
		return err
	}
	if waitsForLock[args[0]] {
		args = slices.Insert(slices.Clone(args), 1, "--retry-lock", "5m")
	}
	return r.start(ctx, dir, nil, out, args)
}

// These commands run in the queue and can wait until somebody has finished
// reading. A page must not wait for a long check.
var waitsForLock = map[string]bool{"backup": true, "copy": true, "tag": true, "forget": true, "prune": true, "check": true, "key": true}

func isLocked(err error) bool {
	var failure *exec.ExitError
	return errors.As(err, &failure) && failure.ExitCode() == 11
}

// clearDeadLocks removes what a killed process or a power cut left behind.
// Restic itself decides: only locks without a living process on this server,
// or locks that nobody has renewed for half an hour. A copy locks its source too.
func (r Repository) clearDeadLocks(ctx context.Context, args []string) error {
	unlock := []string{"unlock"}
	for i := 1; i+1 < len(args) && args[i] != "--"; i++ {
		if args[i] == "-o" {
			unlock = append(unlock, "-o", args[i+1])
		}
	}
	if err := r.start(ctx, r.Work, nil, nil, unlock); err != nil || args[0] != "copy" {
		return err
	}
	for _, kv := range r.Env {
		if repo, ok := strings.CutPrefix(kv, "RESTIC_FROM_REPOSITORY="); ok {
			r.Repo = repo
		}
		if key, ok := strings.CutPrefix(kv, "RESTIC_FROM_PASSWORD_FILE="); ok {
			r.Key = key
		}
	}
	return r.start(ctx, r.Work, nil, nil, unlock)
}

// start runs the engine once with arguments that are already checked.
func (r Repository) start(ctx context.Context, dir string, in io.Reader, out io.Writer, args []string) error {
	key := r.Key
	if r.Keyless {
		key, args = "", append(slices.Clone(args), "--insecure-no-password")
	}
	if args[0] == "check" && !slices.Contains(args, "--no-cache") {
		// A check has a cache of its own. When the server runs out of memory and
		// kills it, that cache stays, and every night could add another one.
		old, _ := filepath.Glob(filepath.Join(r.Work, "cache", "restic-check-cache-*"))
		for _, dir := range old {
			os.RemoveAll(dir)
		}
	}
	// Restic needs a chance to release its own repository lock on an
	// interrupt. Keep the process-group kill as a bounded fallback.
	run, force := context.WithCancel(context.WithoutCancel(ctx))
	defer force()
	cmd := exec.CommandContext(run, r.Restic, args...)
	cmd.Stdin = in
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=/root", "LANG=C", "GOMAXPROCS=2", "RESTIC_REPOSITORY=" + r.Repo, "RESTIC_PASSWORD_FILE=" + key, "RESTIC_CACHE_DIR=" + r.Work + "/cache", "TMPDIR=" + r.Work}, r.credentials()...)
	if hint := r.keyHint(); hint != "" {
		cmd.Env = append(cmd.Env, "RESTIC_KEY_HINT="+hint)
	}
	system.Isolate(cmd)
	// A rejected path, a full staging disk or a limit can stop a consumer
	// early. Drain the output so restic can release its shared lock before a
	// failed capture's private draft is discarded.
	var sink *dumpSink
	if out != nil {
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

func (r Repository) Snapshots(ctx context.Context) ([]Point, error) {
	if r.ExpectedID() != "" {
		if err := r.VerifyIdentity(ctx); err != nil {
			return nil, err
		}
	}
	return r.ReadPoints(ctx, false)
}
func (r Repository) ReadPoints(ctx context.Context, unlocked bool) ([]Point, error) {
	var buf system.Bounded
	args := []string{"snapshots", "--json", "--host", r.ID, "--tag", "ready"}
	if unlocked {
		args = append(args, "--no-lock", "--no-cache")
	}
	if err := r.Run(ctx, r.Work, &buf, args...); err != nil {
		return nil, err
	}
	return r.ParsePoints(buf.Bytes())
}

func (r Repository) ParsePoints(data []byte) ([]Point, error) {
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
		if p.Hostname != r.ID || !system.Digest.MatchString(p.ID) || !slices.Contains(p.Tags, "ready") {
			return nil, refuse.Denied
		}
		if p.Original == "" {
			p.Original = p.ID
		}
		if !system.Digest.MatchString(p.Original) || !system.Digest.MatchString(p.Tree) {
			return nil, refuse.Invalid
		}
		pt := Point{ID: p.ID, Original: p.Original, Tree: p.Tree, Time: p.Time, Files: p.Summary.Files, Bytes: p.Summary.Bytes, Added: p.Summary.Added}
		if err := pt.ReadTags(p.Tags); err != nil {
			return nil, err
		}
		if slices.Contains(p.Tags, archivePayload) {
			if pt.Archive == nil || pt.Files != 1 || pt.Bytes != pt.Archive.Bytes || pt.Account || pt.PlanID != "" || pt.RunID != "" {
				return nil, refuse.Invalid
			}
			if _, ok := payloads[pt.Archive.Source]; ok {
				return nil, refuse.Invalid
			}
			payloads[pt.Archive.Source] = pt
			continue
		}
		if pt.Archive != nil && pt.Archive.Source != pt.Original {
			return nil, refuse.Invalid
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
				return nil, refuse.Invalid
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
func (r Repository) Backup(ctx context.Context, dir string) error {
	st, err := os.Lstat(filepath.Join(dir, "homedir"))
	if err != nil || !st.IsDir() {
		return errors.New("missing account home in package")
	}
	return r.Store(ctx, dir, "account")
}

func (r Repository) Store(ctx context.Context, dir, kind string) error {
	return r.StorePlan(ctx, dir, kind, plan.BackupPlan{})
}

// ShownName is an unusual name as people can read it. It never opens a file.
func ShownName(p string) string {
	p = strings.Map(func(r rune) rune {
		if r == '\\' || unicode.IsControl(r) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(p, string(utf8.RuneError)))
	return strings.ToValidUTF8(p[:min(len(p), 4096)], "")
}

func AllowedPath(uid uint32, action, p string) bool {
	if uid == 0 && p == "" && action == "browse" {
		return true
	}
	if !system.ExactPath(p) {
		return false
	}
	if system.HomePath(p) {
		return true
	}
	return uid == 0 && (action == "browse" || action == "download")
}

// maxListing is how much of a listing the service keeps. An account can fill a
// folder without end, and the memory belongs to everybody.
const maxListing = 64 << 20

// eachLine passes on one line at a time. A long listing is never in memory as
// a whole.
type eachLine struct {
	rest []byte
	read func([]byte) error
}

func (w *eachLine) Write(p []byte) (int, error) {
	w.rest = append(w.rest, p...)
	for {
		line, rest, ok := bytes.Cut(w.rest, []byte("\n"))
		if !ok {
			return len(p), nil
		}
		w.rest = rest
		if err := w.read(line); err != nil {
			return 0, err
		}
	}
}

func (r Repository) lines(ctx context.Context, read func([]byte) error, args ...string) error {
	w := &eachLine{read: read}
	if err := r.Run(ctx, r.Work, w, args...); err != nil {
		return err
	}
	if len(w.rest) > 0 {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (r Repository) Browse(ctx context.Context, id, p string) (Node, []Node, error) {
	var nodes []Node
	kept := 0
	current, err := r.list(ctx, id, p, func(n Node, size int) error {
		if kept += size; kept > maxListing {
			return refuse.TooLarge
		}
		nodes = append(nodes, n)
		return nil
	})
	if err != nil {
		return Node{}, nil, err
	}
	return current, nodes, nil
}

// Entry reads one file or folder, but not what is inside.
func (r Repository) Entry(ctx context.Context, id, p string) (Node, error) {
	return r.list(ctx, id, p, nil)
}

func (r Repository) list(ctx context.Context, id, p string, inside func(Node, int) error) (Node, error) {
	if !system.Digest.MatchString(id) || (p != "" && !system.ExactPath(p)) {
		return Node{}, refuse.Invalid
	}
	var current Node
	if p == "" {
		current = Node{Type: "dir", Path: "/"}
	}
	err := r.lines(ctx, func(line []byte) error {
		if inside == nil && current.Path != "" {
			return nil
		}
		var row struct {
			Node
			GID uint32
		}
		if err := json.Unmarshal(line, &row); err != nil {
			return err
		}
		n := row.Node
		n.Web = row.GID == 65534 || row.GID == 99
		if n.Path == "/"+p {
			current = n
			return nil
		}
		if inside == nil || path.Dir(n.Path) != "/"+p || n.Path != path.Join("/", p, n.Name) || !system.ExactPath(strings.TrimPrefix(n.Path, "/")) {
			return nil
		}
		// Restic lists bytes that are no text as this sign, and then does
		// not find the name again.
		n.WholeFolder = strings.ContainsRune(n.Name, utf8.RuneError)
		return inside(n, len(line))
	}, "ls", "--json", id, "/"+p)
	if err != nil {
		return Node{}, err
	}
	if current.Type != "dir" && current.Type != "file" {
		return Node{}, refuse.Missing
	}
	return current, nil
}

func (r Repository) Export(ctx context.Context, id, p string, out *os.File) (Node, error) {
	node, err := r.Entry(ctx, id, p)
	if err != nil {
		return Node{}, err
	}
	if err = r.Run(ctx, r.Work, &system.GuardedFile{File: out, Guest: r.Guest}, "dump", id, "/"+p); err != nil {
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

func (r Repository) Recover(ctx context.Context, id string) (string, error) {
	if r.Directory != "" {
		return r.RestoreTree(ctx, id, r.Name, false)
	}
	return r.RestoreTree(ctx, id, "cpmove-"+r.Name, false)
}
func (r Repository) RestoreTree(ctx context.Context, id, name string, requireAccount bool) (string, error) {
	pts, err := r.Snapshots(ctx)
	if err != nil {
		return "", err
	}
	if !HasPoint(pts, id) {
		return "", refuse.Missing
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
				return r.ExportArchive(ctx, p, p.Archive.Format)
			}
			if err := system.CheckSpace(r.Work, p.Bytes); err != nil {
				return "", err
			}
		}
	}
	tmp, err := os.MkdirTemp(r.Work, "recovery-")
	if err != nil {
		return "", err
	}
	dest := filepath.Join(tmp, name)
	if err = r.Run(ctx, r.Work, nil, "restore", "--verify", "--target", dest, id); err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	return dest, nil
}

func HasPoint(pts []Point, id string) bool {
	_, ok := FindPoint(pts, id)
	return ok
}

func (r Repository) Deliver(ctx context.Context, src *os.File, n Node, folder string) error {
	u, _, err := account.Identify(r.Name)
	if err != nil || u != r.Identity {
		return refuse.Denied
	}
	cmd := exec.CommandContext(ctx, system.Binary, "extract", folder, n.Type, strings.TrimPrefix(n.Path, "/"))
	cmd.Dir = u.Home
	cmd.Env = []string{"HOME=" + u.Home}
	cmd.Stdin = src
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: u.UID, Gid: u.GID, Groups: []uint32{}}}
	system.Isolate(cmd)
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 3 {
			return system.Omitted
		}
		if exit != nil && exit.ExitCode() == 5 {
			return system.AccountFull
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
func (r Repository) Compare(ctx context.Context, before, after string) ([]Change, error) {
	if !system.Digest.MatchString(before) || !system.Digest.MatchString(after) || before == after {
		return nil, refuse.Invalid
	}
	suffix := ":/homedir"
	if r.Directory != "" {
		suffix = ""
	}
	var changes []Change
	kept := 0
	err := r.lines(ctx, func(line []byte) error {
		var row struct {
			Change
			Type string `json:"message_type"`
		}
		if err := json.Unmarshal(line, &row); err != nil {
			return err
		}
		if row.Type != "change" {
			return nil
		}
		name := strings.TrimSuffix(row.Path, "/")
		if !strings.HasPrefix(name, "/") || !system.SafeName("homedir"+name) {
			return refuse.Invalid
		}
		if !system.ExactPath("homedir" + name) {
			row.Path = ShownName(row.Path)
		}
		if kept += len(line); kept > maxListing {
			return refuse.TooLarge
		}
		changes = append(changes, row.Change)
		return nil
	}, "diff", "--json", before+suffix, after+suffix)
	if err != nil {
		return nil, err
	}
	return changes, nil
}
