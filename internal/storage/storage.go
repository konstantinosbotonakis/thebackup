// Package storage keeps backups with restic, on this server, over SFTP or on
// S3.
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

func EnrolDirectory(ctx context.Context, name, dir, repo string, encrypt bool) error {
	if !system.Username.MatchString(name) || name == "root" {
		return refuse.Invalid
	}
	if err := system.CheckDirectory(dir, repo); err != nil {
		return err
	}
	return Initialise(ctx, account.Account{Identity: account.Identity{Name: name}, ID: system.Token(), Directory: dir, Repo: repo, Open: !encrypt})
}

// Only root-managed profiles can supply a path or remote address.
// The browser sends the label. It cannot supply options to SSH or restic.
func Profiles() (map[string]string, error) { return ProfilesAt(system.ConfigDir) }

func Initialise(ctx context.Context, a account.Account) error {
	p := filepath.Join(system.ConfigDir, a.Name+".json")
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		return errors.New("account already configured or inaccessible")
	}
	if err := InitRepository(ctx, &a); err != nil {
		return err
	}
	if err := system.WriteJSON(p, a); err != nil {
		return err
	}
	fmt.Println("Enrolled", a.Name+". Preserve the private configuration and key off site before scheduling backups.")
	return nil
}

// AddressTaken leaves whatever is at the address as it is. It can belong to
// another server or to an earlier installation.
var AddressTaken = errors.New("something at this address keeps a new repository from being made")

// addressTaken asks why no repository could be made. The new key opens nothing
// that was there before. The engine answers 12 for a repository with other keys,
// and 10 when the place answers but holds no finished repository. A place that
// cannot be reached or refuses the login gives neither.
func (r Repository) addressTaken(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := r.ReadIdentity(ctx)
	var failure *exec.ExitError
	return errors.As(err, &failure) && (failure.ExitCode() == 12 || failure.ExitCode() == 10)
}

func InitRepository(ctx context.Context, a *account.Account) error {
	r, err := For(*a)
	if err != nil {
		return err
	}
	if _, err = r.StorageArgs(ctx, []string{"init"}); err != nil {
		return err
	}
	if err = system.CreateKey(r.Key); err != nil {
		return err
	}
	id, err := r.InitStorage(ctx, false)
	if err != nil && r.addressTaken(ctx) {
		// No repository knows the new key, so it is of no use to anybody.
		return errors.Join(fmt.Errorf("%w: %w", AddressTaken, err), os.Remove(r.Key))
	}
	if err != nil {
		return fmt.Errorf("repository initialisation failed, key retained in %s: %w", r.Key, err)
	}
	if err = r.SetEncryption(ctx, !a.Open); err != nil {
		return fmt.Errorf("repository created, but its encryption could not be set, key retained in %s: %w", r.Key, err)
	}
	a.RepositoryIDs = map[string]string{a.ID: id}
	return nil
}

const MailFilterTag = "tb-mail-filter:1"

func (p Point) Supports(part string) bool {
	return !p.Partial || slices.Contains(p.Parts, "account") || slices.Contains(p.Parts, part)
}

func (p Point) HasFiles() bool {
	return p.Supports("home") || p.Supports("mail") || p.Supports("directory")
}

func (p Point) Comparable(other Point) bool {
	return p.HasFiles() && other.HasFiles() && p.Partial == other.Partial && (!p.Partial || p.Group == other.Group)
}

func FindPoint(points []Point, id string) (Point, bool) {
	if system.Digest.MatchString(id) {
		for _, p := range points {
			if p.ID == id {
				return p, true
			}
		}
	}
	return Point{}, false
}

// Expired names the backups that no rule keeps. Days, weeks and months are those
// of the place where the schedule runs. Two backups on two days there can fall on
// one day in UTC when the clocks change.
func Expired(p plan.Retention, place *time.Location, points []Point, notes map[string]plan.Annotation) []string {
	if p.Last < 2 || !p.Valid() {
		return nil
	}
	seen := map[string]bool{}
	keep := func(key string, n int) bool {
		if seen[key] {
			return false
		}
		seen[key] = true
		return n > 0
	}
	d, w, m := p.Daily, p.Weekly, p.Monthly
	var ids []string
	for i, pt := range points {
		if pt.Time.IsZero() || !system.Digest.MatchString(pt.ID) || i > 0 && pt.Time.After(points[i-1].Time) {
			return nil
		}
		t := pt.Time.In(place)
		y, week := t.ISOWeek()
		protect := i < p.Last || notes[pt.ID].Pinned
		if keep("d"+t.Format(time.DateOnly), d) {
			d--
			protect = true
		}
		if keep(fmt.Sprintf("w%d/%d", y, week), w) {
			w--
			protect = true
		}
		if keep("m"+t.Format("2006-01"), m) {
			m--
			protect = true
		}
		if !protect {
			ids = append(ids, pt.ID)
		}
	}
	return ids
}

type BindingView struct {
	Account, Label, Type, Destination string
	Pinned, Open                      bool
	Limits                            Limits
	Version                           string
	Held                              bool
	Address                           string
}

type View struct {
	Profiles     []Profile
	Repositories []BindingView
}
type Check struct {
	Pinned     bool
	Points     int
	Latest     time.Time
	Referenced int64
}

func (r Repository) ExpectedID() string {
	return r.RepositoryIDs[strings.TrimSuffix(filepath.Base(r.Key), ".key")]
}
func (r Repository) ReadIdentity(ctx context.Context) (string, error) {
	var out system.Bounded
	if err := r.Run(ctx, r.Work, &out, "cat", "config", "--no-lock", "--no-cache"); err != nil {
		return "", err
	}
	var info struct{ ID string }
	if json.Unmarshal(out.Bytes(), &info) != nil || !system.Digest.MatchString(info.ID) {
		return "", refuse.StorageUnknown
	}
	return info.ID, nil
}
func (r Repository) VerifyIdentity(ctx context.Context) error {
	id, err := r.ReadIdentity(ctx)
	if err != nil {
		return err
	}
	if expected := r.ExpectedID(); expected != "" && expected != id {
		return Mismatch
	}
	return nil
}
func (r Repository) CheckWrite(ctx context.Context, command string) error {
	if _, err := r.StorageArgs(ctx, []string{command}); err != nil {
		return err
	}
	if r.ExpectedID() == "" {
		return nil
	}
	return r.VerifyIdentity(ctx)
}

func (r Repository) InitStorage(ctx context.Context, copyParams bool) (string, error) {
	var out system.Bounded
	args := []string{"init", "--json"}
	if copyParams {
		args = append(args, "--copy-chunker-params")
	}
	if err := r.Run(ctx, r.Work, &out, args...); err != nil {
		return "", err
	}
	var info struct{ ID string }
	if json.Unmarshal(out.Bytes(), &info) != nil || !system.Digest.MatchString(info.ID) {
		return "", refuse.StorageUnknown
	}
	return info.ID, nil
}
func (r Repository) InspectStorage(ctx context.Context) (Check, error) {
	var result Check
	if err := r.VerifyIdentity(ctx); err != nil {
		return result, err
	}
	pts, err := r.ReadPoints(ctx, true)
	if err != nil {
		return result, err
	}
	for _, pt := range pts {
		if pt.Archive != nil && pt.Archive.Snapshot == "" {
			return result, ArchiveIncomplete
		}
	}
	var out system.Bounded
	// With the local cache. Without it, every folder of every backup is a request
	// of its own, which takes minutes at a distant server.
	if err = r.Run(ctx, r.Work, &out, "stats", "--mode", "raw-data", "--json", "--no-lock"); err != nil {
		return result, err
	}
	var stats struct {
		Size *int64 `json:"total_size"`
	}
	if json.Unmarshal(out.Bytes(), &stats) != nil || stats.Size == nil || *stats.Size < 0 {
		return result, refuse.StorageUnknown
	}
	result = Check{Pinned: r.ExpectedID() != "", Points: len(pts), Referenced: *stats.Size}
	if len(pts) > 0 {
		result.Latest = pts[0].Time
	}
	return result, nil
}

// No arbitrary paths, hosts or backend options come from the panel.
func PrepareStorage(base string) error {
	if !filepath.IsAbs(base) {
		return nil
	}
	if !system.Inside(filepath.Join(system.DataDir, "repositories"), base) {
		for _, reserved := range []string{system.ConfigDir, system.DataDir, "/proc", "/sys", "/dev", "/run"} {
			if system.Inside(reserved, base) || system.Inside(base, reserved) {
				return refuse.Invalid
			}
		}
	}
	for p := base; p != "/"; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
			return refuse.StorageUnknown
		}
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return refuse.StorageUnknown
	}
	return nil
}
