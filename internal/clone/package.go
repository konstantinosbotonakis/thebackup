package clone

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

func args(c groups.CloneSpec, name, dir string) []string {
	a := []string{"--incremental", "--skipresellerconfig"}
	if !c.SkipArgs("mysql") || !c.SkipArgs("postgres") {
		a = append(a, "--dbbackup=all")
	}
	for _, opt := range [][2]string{{"mail", "--skipmail"}, {"mailconfig", "--skipmailconfig"}, {"mailconfig", "--skipmailman"}, {"mysql", "--skipmysql"}, {"postgres", "--skippgsql"}, {"ftp", "--skipftpusers"}, {"cron", "--skipcron"}, {"dns", "--skipdnszones"}, {"ssl", "--skipssl"}} {
		if c.SkipArgs(opt[0]) {
			a = append(a, opt[1])
		}
	}
	return append(a, name, dir)
}

// Check the staged tree as well as asking pkgacct to omit components.
// Home rules use paths relative to homedir and never select package metadata.
func omit(c groups.CloneSpec, rel string, exclude []string) bool {
	if strings.HasPrefix(rel, "homedir/") {
		sub := strings.TrimPrefix(rel, "homedir/")
		switch {
		case system.Inside("mail", sub):
			if c.SkipArgs("mail") {
				return true
			}
		case system.Inside("etc", sub):
			if c.SkipArgs("mailconfig") {
				return true
			}
		case system.Inside("ssl", sub):
			if c.SkipArgs("ssl") {
				return true
			}
		case c.SkipArgs("home"):
			return true
		}
		for _, rule := range exclude {
			candidate := sub
			if strings.HasPrefix(rule, "**/") {
				rule = strings.TrimPrefix(rule, "**/")
				for tail := sub; tail != ""; {
					if match, _ := path.Match(rule, tail); match {
						return true
					}
					_, tail, _ = strings.Cut(tail, "/")
				}
				continue
			}
			if !strings.Contains(rule, "/") {
				candidate = path.Base(sub)
			}
			if match, _ := path.Match(rule, candidate); match {
				return true
			}
		}
	}
	for _, part := range []string{"mysql", "postgres", "ftp", "cron", "dns", "ssl"} {
		if c.SkipArgs(part) {
			for _, root := range plan.ComponentPaths[part] {
				if system.Inside(root, rel) {
					return true
				}
			}
		}
	}
	return false
}

func MakeClonePackage(ctx context.Context, g groups.GroupJob, q Request, dir string, stats *job.CloneStats) (*os.File, cloneManifest, error) {
	var m cloneManifest
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/scripts/pkgacct", args(*g.Clone, q.Account, dir)...)
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	system.Isolate(cmd)
	if cmd.Run() != nil || system.Private(dir, true) != nil {
		return nil, m, refuse.AccountPackageInvalid
	}
	base := "cpmove-" + q.Account
	src := filepath.Join(dir, base)
	st, err := os.Lstat(src)
	if err != nil || !st.IsDir() {
		return nil, m, refuse.AccountPackageInvalid
	}
	f, err := os.OpenFile(filepath.Join(dir, base+".tar"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, m, err
	}
	h := sha256.New()
	err = writeCloneTar(ctx, src, base, *g.Clone, g.Plan.Scope.Exclude, io.MultiWriter(&system.GuardedFile{File: f}, h), stats)
	if err == nil {
		m.Bytes, err = f.Seek(0, io.SeekCurrent)
	}
	if err == nil {
		m.Digest = hex.EncodeToString(h.Sum(nil))
		err = verifyClonePackage(ctx, f, q, m)
	}
	if err != nil {
		f.Close()
		return nil, m, err
	}
	stats.Bytes = m.Bytes
	return f, m, nil
}

func writeCloneTar(ctx context.Context, src, base string, c groups.CloneSpec, exclude []string, out io.Writer, stats *job.CloneStats) error {
	root, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer root.Close()
	tw := tar.NewWriter(out)
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if rel != "." && !system.ValidPath(rel) {
			return refuse.AccountPackageInvalid
		}
		if omit(c, rel, exclude) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		var link string
		if st.Mode()&fs.ModeSymlink != 0 {
			link, err = root.Readlink(rel)
			if err != nil {
				return err
			}
			if !strings.HasPrefix(rel, "homedir/") || !system.ValidPath(link) {
				stats.Skipped++
				return nil
			}
		} else if !st.IsDir() && !st.Mode().IsRegular() {
			stats.Skipped++
			return nil
		}
		head, err := tar.FileInfoHeader(st, link)
		if err != nil {
			return err
		}
		head.Name = path.Join(base, rel)
		if d.IsDir() {
			head.Name += "/"
		}
		head.Mode &= 0777
		if err = tw.WriteHeader(head); err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return nil
		}
		f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		now, err := f.Stat()
		if err != nil || !os.SameFile(st, now) || !now.Mode().IsRegular() {
			return refuse.AccountPackageInvalid
		}
		_, err = io.CopyN(tw, f, st.Size())
		return err
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

// Verify the exact bytes ultimately handed to cPanel. Every ancestor must
// have already appeared as a directory. No link may become a parent.
func verifyClonePackage(ctx context.Context, f *os.File, q Request, m cloneManifest) error {
	st, err := f.Stat()
	if err != nil || !m.valid() || st.Size() != m.Bytes {
		return refuse.AccountPackageInvalid
	}
	stop := context.AfterFunc(ctx, func() { f.Close() })
	defer stop()
	h := sha256.New()
	rd := io.TeeReader(io.NewSectionReader(f, 0, m.Bytes), h)
	tr := tar.NewReader(rd)
	base := "cpmove-" + q.Account
	seen := map[string]bool{".": true}
	var config bool
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return refuse.AccountPackageInvalid
		}
		p := strings.TrimSuffix(header.Name, "/")
		_, dup := seen[p]
		if !system.ValidPath(p) || !system.Inside(base, p) || dup || !seen[path.Dir(p)] || header.Mode&^0777 != 0 {
			return refuse.AccountPackageInvalid
		}
		seen[p] = header.Typeflag == tar.TypeDir
		switch header.Typeflag {
		case tar.TypeReg, tar.TypeDir:
		case tar.TypeSymlink:
			if !strings.HasPrefix(p, base+"/homedir/") || !system.ValidPath(header.Linkname) {
				return refuse.AccountPackageInvalid
			}
		default:
			return refuse.AccountPackageInvalid
		}
		if strings.HasPrefix(p, base+"/cp/") {
			if p != base+"/cp/"+q.Account || header.Typeflag != tar.TypeReg || header.Size < 1 || header.Size > 4<<20 {
				return refuse.AccountPackageInvalid
			}
			scan := bufio.NewScanner(tr)
			for scan.Scan() {
				k, v, _ := strings.Cut(scan.Text(), "=")
				if k == "USER" && v != q.Account || k == "DNS" && v != q.Domain {
					return refuse.AccountPackageInvalid
				}
				if k == "DNS" {
					config = true
				}
			}
			if scan.Err() != nil {
				return refuse.AccountPackageInvalid
			}
		}
	}
	if !config || !seen[base+"/homedir"] {
		return refuse.AccountPackageInvalid
	}
	if n, err := io.Copy(io.Discard, rd); err != nil || n != 0 || hex.EncodeToString(h.Sum(nil)) != m.Digest {
		return refuse.AccountPackageInvalid
	}
	return ctx.Err()
}
