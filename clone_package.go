package main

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
	"regexp"
	"slices"
	"strings"
	"syscall"
)

type cloneSpec struct {
	Peer, Version    string
	Refresh, Suspend bool
	Owner, Package   string
	Skip             []string
}

var clonePackageName = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$")

func validCloneDefaults(owner, pkg string) bool {
	return (owner == "" || username.MatchString(owner)) && (pkg == "" || clonePackageName.MatchString(pkg))
}
func (c cloneSpec) skip(item string) bool { return slices.Contains(c.Skip, item) }
func (g GroupJob) validClone() bool {
	c := g.Clone
	if c == nil {
		return true
	}
	p := g.Plan
	if !cloneLabel.MatchString(c.Peer) || !digest.MatchString(c.Version) || !validCloneDefaults(c.Owner, c.Package) ||
		p.Retention != (Retention{}) || p.LockDays != 0 || p.Scope.Format != "" || p.Scope.ExcludeJunk ||
		!slices.Equal(p.Scope.Parts, []string{"account"}) || len(p.Scope.Include) > 0 || p.Scope.filteredDB() || len(p.Scope.Exclude) > 256 {
		return false
	}
	for _, rule := range p.Scope.Exclude {
		if strings.Contains(strings.TrimPrefix(rule, "**/"), "**") {
			return false
		}
	}
	for i, s := range c.Skip {
		if !slices.Contains([]string{"home", "mysql", "postgres", "mail", "mailconfig", "ftp", "cron", "dns", "ssl"}, s) || slices.Contains(c.Skip[:i], s) {
			return false
		}
	}
	return !c.skip("mailconfig") || c.skip("mail")
}
func (c cloneSpec) args(name, dir string) []string {
	a := []string{"--incremental", "--skipresellerconfig"}
	if !c.skip("mysql") || !c.skip("postgres") {
		a = append(a, "--dbbackup=all")
	}
	for _, opt := range [][2]string{{"mail", "--skipmail"}, {"mailconfig", "--skipmailconfig"}, {"mailconfig", "--skipmailman"}, {"mysql", "--skipmysql"}, {"postgres", "--skippgsql"}, {"ftp", "--skipftpusers"}, {"cron", "--skipcron"}, {"dns", "--skipdnszones"}, {"ssl", "--skipssl"}} {
		if c.skip(opt[0]) {
			a = append(a, opt[1])
		}
	}
	return append(a, name, dir)
}

// Check the staged tree as well as asking pkgacct to omit components.
// Home rules use paths relative to homedir and never select package metadata.
func (c cloneSpec) omit(rel string, exclude []string) bool {
	if strings.HasPrefix(rel, "homedir/") {
		sub := strings.TrimPrefix(rel, "homedir/")
		switch {
		case inside("mail", sub):
			if c.skip("mail") {
				return true
			}
		case inside("etc", sub):
			if c.skip("mailconfig") {
				return true
			}
		case inside("ssl", sub):
			if c.skip("ssl") {
				return true
			}
		case c.skip("home"):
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
		if c.skip(part) {
			for _, root := range componentPaths[part] {
				if inside(root, rel) {
					return true
				}
			}
		}
	}
	return false
}

func makeClonePackage(ctx context.Context, g GroupJob, q cloneRequest, dir string, stats *cloneStats) (*os.File, cloneManifest, error) {
	var m cloneManifest
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/scripts/pkgacct", g.Clone.args(q.Account, dir)...)
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	isolate(cmd)
	if cmd.Run() != nil || private(dir, true) != nil {
		return nil, m, accountPackageInvalid
	}
	base := "cpmove-" + q.Account
	src := filepath.Join(dir, base)
	st, err := os.Lstat(src)
	if err != nil || !st.IsDir() {
		return nil, m, accountPackageInvalid
	}
	f, err := os.OpenFile(filepath.Join(dir, base+".tar"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, m, err
	}
	h := sha256.New()
	err = writeCloneTar(ctx, src, base, *g.Clone, g.Plan.Scope.Exclude, io.MultiWriter(&guardedFile{file: f}, h), stats)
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

func writeCloneTar(ctx context.Context, src, base string, c cloneSpec, exclude []string, out io.Writer, stats *cloneStats) error {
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
		if rel != "." && !validPath(rel) {
			return accountPackageInvalid
		}
		if c.omit(rel, exclude) {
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
			if !strings.HasPrefix(rel, "homedir/") || !validPath(link) {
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
			return accountPackageInvalid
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
func verifyClonePackage(ctx context.Context, f *os.File, q cloneRequest, m cloneManifest) error {
	st, err := f.Stat()
	if err != nil || !m.valid() || st.Size() != m.Bytes {
		return accountPackageInvalid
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
			return accountPackageInvalid
		}
		p := strings.TrimSuffix(header.Name, "/")
		_, dup := seen[p]
		if !validPath(p) || !inside(base, p) || dup || !seen[path.Dir(p)] || header.Mode&^0777 != 0 {
			return accountPackageInvalid
		}
		seen[p] = header.Typeflag == tar.TypeDir
		switch header.Typeflag {
		case tar.TypeReg, tar.TypeDir:
		case tar.TypeSymlink:
			if !strings.HasPrefix(p, base+"/homedir/") || !validPath(header.Linkname) {
				return accountPackageInvalid
			}
		default:
			return accountPackageInvalid
		}
		if strings.HasPrefix(p, base+"/cp/") {
			if p != base+"/cp/"+q.Account || header.Typeflag != tar.TypeReg || header.Size < 1 || header.Size > 4<<20 {
				return accountPackageInvalid
			}
			scan := bufio.NewScanner(tr)
			for scan.Scan() {
				k, v, _ := strings.Cut(scan.Text(), "=")
				if k == "USER" && v != q.Account || k == "DNS" && v != q.Domain {
					return accountPackageInvalid
				}
				if k == "DNS" {
					config = true
				}
			}
			if scan.Err() != nil {
				return accountPackageInvalid
			}
		}
	}
	if !config || !seen[base+"/homedir"] {
		return accountPackageInvalid
	}
	if n, err := io.Copy(io.Discard, rd); err != nil || n != 0 || hex.EncodeToString(h.Sum(nil)) != m.Digest {
		return accountPackageInvalid
	}
	return ctx.Err()
}
