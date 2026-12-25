package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// The last check before cPanel reads the package as root. Whoever controls the
// storage place also controls what is in it, so accept only plain files and
// folders of this account, and links only inside its home folder.
func checkAccountPackage(in io.Reader, name string) error {
	tr := tar.NewReader(in)
	prefix := "cpmove-" + name + "/"
	var home, config bool
	links := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || !strings.HasPrefix(h.Name, prefix) {
			return accountPackageInvalid
		}
		p := strings.TrimSuffix(strings.TrimPrefix(h.Name, prefix), "/")
		if p == "" && h.Name == prefix && h.Typeflag == tar.TypeDir {
			continue
		}
		if !safeName(p) || !strings.HasPrefix(p, "homedir/") && !validPath(p) {
			return accountPackageInvalid
		}
		for up := p; up != "."; up = path.Dir(up) {
			if links[up] {
				return accountPackageInvalid
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
		case tar.TypeReg:
			if h.Mode&06000 != 0 {
				return accountPackageInvalid
			}
		case tar.TypeSymlink:
			if !validLink(h.Linkname) || !strings.HasPrefix(p, "homedir/") {
				return accountPackageInvalid
			}
			links[p] = true
		default:
			return accountPackageInvalid
		}
		switch {
		case p == "homedir":
			if home || h.Typeflag != tar.TypeDir {
				return accountPackageInvalid
			}
			home = true
		case p == "cp":
			if h.Typeflag != tar.TypeDir {
				return accountPackageInvalid
			}
		case strings.HasPrefix(p, "cp/"):
			if config || p != "cp/"+name || h.Typeflag != tar.TypeReg || h.Size < 1 || h.Size > 4<<20 {
				return accountPackageInvalid
			}
			lines := bufio.NewScanner(tr)
			for lines.Scan() {
				if key, value, ok := strings.Cut(lines.Text(), "="); ok && key == "USER" && value != name {
					return accountPackageInvalid
				}
			}
			if lines.Err() != nil {
				return accountPackageInvalid
			}
			config = true
		}
	}
	if !home || !config {
		return accountPackageInvalid
	}
	_, err := io.Copy(io.Discard, in)
	return err
}

// Remove only the two names this service can stage. A transfer with an
// uncertain outcome keeps its input until the operator explicitly reviews it.
func (r Repository) releaseStaging(id string) error {
	if !digest.MatchString(id) || !username.MatchString(r.Name) {
		return invalid
	}
	dir := filepath.Join(r.Work, "creating-"+id)
	if err := private(dir, true); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	for _, suffix := range []string{".tar", ".tar.gz"} {
		if err := os.Remove(filepath.Join(dir, "cpmove-"+r.Name+suffix)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return os.Remove(dir)
}

func (r Repository) stageAccount(ctx context.Context, pt Point, jobID string) (string, error) {
	dir := filepath.Join(r.Work, "creating-"+jobID)
	if err := os.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	ready := false
	defer func() {
		if !ready {
			os.RemoveAll(dir)
		}
	}()
	format := plainTar
	if pt.Archive != nil {
		format = pt.Archive.Format
	}
	f, err := os.OpenFile(filepath.Join(dir, "cpmove-"+r.Name+"."+string(format)), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	// Never hand over a stored archive as it is. Build the package from the
	// files again, which leaves out everything that does not belong in one.
	if err = checkSpace(dir, pt.Bytes); err != nil {
		return "", err
	}
	if err = r.writePackage(ctx, pt, format, false, &guardedFile{file: f}); err != nil {
		return "", err
	}
	if err = f.Sync(); err != nil {
		return "", err
	}
	if _, err = f.Seek(0, 0); err != nil {
		return "", err
	}
	// Interrupt long tar verification as well as the restic subprocess.
	stop := context.AfterFunc(ctx, func() { f.Close() })
	defer stop()
	var in io.Reader = f
	if format == gzipTar {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return "", archiveIncomplete
		}
		defer gz.Close()
		in = gz
	}
	if err = checkAccountPackage(in, r.Name); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	ready = true
	return f.Name(), nil
}

func (t *Tenant) createAccount(ctx context.Context, j *Job) error {
	if t.repo.Held == nil || j.UID != 0 || !digest.MatchString(j.ID) || !digest.MatchString(j.Point) || j.Attempt != 1 {
		return denied
	}
	r, err := t.repo.accountSource(j.Target)
	if err != nil {
		return err
	}
	if err = r.vacant(); err != nil {
		return err
	}
	if err = t.checkConditions(*j); err != nil {
		return err
	}
	points, err := r.snapshots(ctx)
	if err != nil {
		return err
	}
	pt, ok := findPoint(points, j.Point)
	if !ok || !fullPackage(pt) {
		return missing
	}
	dest, err := r.stageAccount(ctx, pt, j.ID)
	if err != nil {
		return err
	}
	// A failed handoff can leave work in cPanel's own queue. Keep that
	// private package for inspection rather than racing the transfer.
	uncertain := false
	defer func() {
		if !uncertain {
			os.RemoveAll(filepath.Dir(dest))
		}
	}()
	if err = t.beforeHooks(ctx, j); err != nil {
		return err
	}
	lock, err := acquire("restorepkg.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = r.vacant(); err != nil {
		return err
	}
	if err = t.checkConditions(*j); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	j.Stage = "applyAccount"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	if err = r.vacant(); err != nil {
		return err
	}
	if err = t.checkConditions(*j); err != nil {
		return err
	}
	who, err := restorePackage(ctx, r.Name, dest)
	if err != nil {
		uncertain = true
		return errors.Join(accountUnconfirmed, err)
	}
	j.Result = reviewDigest(who)
	return nil
}
