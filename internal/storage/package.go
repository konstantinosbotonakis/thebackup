package storage

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// Remove only the two names this service can stage. A transfer with an
// uncertain outcome keeps its input until the operator explicitly reviews it.
func (r Repository) ReleaseStaging(id string) error {
	if !system.Digest.MatchString(id) || !system.Username.MatchString(r.Name) {
		return refuse.Invalid
	}
	dir := filepath.Join(r.Work, "creating-"+id)
	if err := system.Private(dir, true); errors.Is(err, os.ErrNotExist) {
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

func (r Repository) StageAccount(ctx context.Context, pt Point, jobID string) (string, error) {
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
	format := plan.PlainTar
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
	if err = system.CheckSpace(dir, pt.Bytes); err != nil {
		return "", err
	}
	if err = r.writePackage(ctx, pt, format, false, &system.GuardedFile{File: f}); err != nil {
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
	if format == plan.GzipTar {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return "", ArchiveIncomplete
		}
		defer gz.Close()
		in = gz
	}
	if err = account.CheckAccountPackage(in, r.Name); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	ready = true
	return f.Name(), nil
}
