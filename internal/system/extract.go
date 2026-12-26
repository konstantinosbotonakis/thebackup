package system

import (
	"archive/tar"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"syscall"

	"thebackup/internal/refuse"
)

var Omitted = errors.New("skipped links or special files")
var AccountFull = refuse.New(http.StatusConflict, "The account has no space left for these files. Free some space or raise its quota, then try again.")

// FullDisk names the most common reason why an account cannot take its files.
func FullDisk(err error) error {
	if errors.Is(err, syscall.EDQUOT) || errors.Is(err, syscall.ENOSPC) {
		return AccountFull
	}
	return err
}

// Runs without privileges. The child receives only a read-only stream and
// writes beneath a new directory in its own home, never over a live file.
func Extract(src io.Reader, folder, kind, selected string) (result error) {
	if !strings.HasPrefix(folder, "TheBackup-") || !Single(folder) || !ExactPath(selected) || !HomePath(selected) {
		return refuse.Invalid
	}
	if err := os.Mkdir(folder, 0700); err != nil {
		return err
	}
	// Half a copy helps nobody, and it could take the last space of the account.
	defer func() {
		if result != nil && result != Omitted {
			result = errors.Join(FullDisk(result), os.RemoveAll(folder))
		}
	}()
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	if kind == "file" {
		return writeFile(root, path.Base(selected), src)
	}
	if kind != "dir" {
		return refuse.Invalid
	}
	var warning error
	tr := tar.NewReader(src)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return warning
		}
		if err != nil {
			return err
		}
		p := strings.TrimSuffix(h.Name, "/")
		if p == "" || p == "." || p == ".." || path.IsAbs(p) || path.Clean(p) != p || strings.HasPrefix(p, "../") || !strings.HasPrefix(p, selected+"/") && p != selected {
			return refuse.Invalid
		}
		p = strings.TrimPrefix(p, path.Dir(selected)+"/")
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(p, 0700)
		case tar.TypeReg:
			if err = root.MkdirAll(path.Dir(p), 0700); err == nil {
				err = writeFile(root, p, tr)
			}
		default:
			warning = Omitted
		}
		if err != nil {
			return err
		}
	}
}

func Single(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00\r\n")
}

func writeFile(root *os.Root, p string, src io.Reader) error {
	out, err := root.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, src)
	return errors.Join(err, out.Close())
}
