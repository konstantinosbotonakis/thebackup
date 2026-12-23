package main

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"path"
	"strings"
)

var omitted = errors.New("skipped links or special files")

// Runs without privileges. The child receives only a read-only stream and
// writes beneath a new directory in its own home, never over a live file.
func extract(src io.Reader, folder, kind, selected string) error {
	if !strings.HasPrefix(folder, "TheBackup-") || !single(folder) || !validPath(selected) || !homePath(selected) {
		return invalid
	}
	if err := os.Mkdir(folder, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	if kind == "file" {
		return writeFile(root, path.Base(selected), src)
	}
	if kind != "dir" {
		return invalid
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
			return invalid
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
			warning = omitted
		}
		if err != nil {
			return err
		}
	}
}

func single(s string) bool {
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
