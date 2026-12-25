package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type archiveFormat string

const (
	plainTar       archiveFormat = "tar"
	gzipTar        archiveFormat = "tar.gz"
	archivePayload               = "tb-archive-data"
)

var archiveUnsafe = errors.New("archive contains an unsafe path, link or unsupported file")
var archiveIncomplete = refuse(http.StatusBadRequest, "archive is missing, incomplete or failed integrity verification")

func (f archiveFormat) valid() bool { return f == "" || f == plainTar || f == gzipTar }

type archiveInfo struct {
	Format         archiveFormat
	Bytes          int64
	SHA256, Source string
	Snapshot, Tree string
}

// Both repository objects receive the same descriptor only after the
// archive has been read back. Restic preserves Original across copies.
func (a archiveInfo) tag() string {
	return "tb-archive:" + string(a.Format) + ":" + strconv.FormatInt(a.Bytes, 10) + ":" + a.SHA256 + ":" + a.Source
}

func parseArchive(v string) (*archiveInfo, error) {
	parts := strings.Split(v, ":")
	if len(parts) != 4 {
		return nil, invalid
	}
	n, err := strconv.ParseInt(parts[1], 10, 64)
	f := archiveFormat(parts[0])
	if err != nil || n < 1 || strconv.FormatInt(n, 10) != parts[1] || f == "" || !f.valid() || !digest.MatchString(parts[2]) || !digest.MatchString(parts[3]) {
		return nil, invalid
	}
	return &archiveInfo{Format: f, Bytes: n, SHA256: parts[2], Source: parts[3]}, nil
}

func (r Repository) archiveRoot(pt Point, home bool) string {
	switch {
	case home:
		return "home-" + r.Name
	case pt.Partial:
		return "partial-" + r.Name
	case pt.Account:
		return "cpmove-" + r.Name
	default:
		return "directory-" + r.Name
	}
}

type archiveDigest struct {
	hash.Hash
	size int64
}

func (d *archiveDigest) Write(b []byte) (int, error) {
	n, err := d.Hash.Write(b)
	d.size += int64(n)
	return n, err
}
func (d *archiveDigest) sum() string { return hex.EncodeToString(d.Sum(nil)) }

// A bounded streaming pipeline. The producer's exit status matters even
// when it wrote a well-formed prefix or the consumer returned early.
func streamArchive(write func(io.Writer) error, read func(io.Reader) error) error {
	in, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := write(out)
		out.CloseWithError(err)
		done <- err
	}()
	err := read(in)
	in.CloseWithError(err)
	return errors.Join(err, <-done)
}

// A home folder can link anywhere. Every cPanel account links to its logs
// outside the home. A link is only dangerous when something is written through
// it, so callers refuse any entry below one instead of judging where it leads.
func validLink(dest string) bool {
	return dest != "" && len(dest) <= 4096 && !strings.Contains(dest, "\x00")
}

// A portable package is built from the immutable, already filtered tree.
// Never follow a symlink or accept an archive path from the browser.
func packageTar(reader io.Reader, output io.Writer, root string, pt Point, format archiveFormat, home bool) error {
	if !single(root) || !format.valid() || format == "" {
		return invalid
	}
	var gz *gzip.Writer
	if format == gzipTar {
		gz, _ = gzip.NewWriterLevel(output, gzip.BestSpeed)
		output = gz
	}
	tw := tar.NewWriter(output)
	if err := tw.WriteHeader(&tar.Header{Name: root + "/", Mode: 0700, Typeflag: tar.TypeDir}); err != nil {
		return err
	}
	tr := tar.NewReader(reader)
	var files, total int64
	foundHome := false
	links := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return archiveIncomplete
		}
		name := strings.TrimSuffix(h.Name, "/")
		// cPanel chooses the names beside the home folder.
		if !safeName(name) || !strings.HasPrefix(name, "homedir/") && !validPath(name) {
			return archiveUnsafe
		}
		if name == "homedir" && h.Typeflag == tar.TypeDir {
			foundHome = true
			if home {
				continue
			}
		}
		if home {
			var ok bool
			name, ok = strings.CutPrefix(name, "homedir/")
			if !ok || !safeName(name) {
				return archiveUnsafe
			}
		}
		for p := name; p != "."; p = path.Dir(p) {
			if links[p] {
				return archiveUnsafe
			}
		}
		h.Name = root + "/" + name
		switch h.Typeflag {
		case tar.TypeReg:
			files++
			// Restored programs never run with the rights of their owner.
			h.Mode &^= 06000
			if h.Size < 0 || h.Size > 1<<63-1-total {
				return archiveIncomplete
			}
			total += h.Size
		case tar.TypeDir:
			h.Name += "/"
		case tar.TypeSymlink:
			// cPanel reads the parts beside the home folder as root.
			if !validLink(h.Linkname) || pt.Account && !home && !strings.HasPrefix(name, "homedir/") {
				return archiveUnsafe
			}
			links[name] = true
		default:
			return archiveUnsafe
		}
		// Rebuild path metadata rather than copying untrusted PAX overrides.
		h.Format = tar.FormatPAX
		h.PAXRecords = nil
		if err = tw.WriteHeader(h); err != nil {
			return err
		}
		if h.Typeflag == tar.TypeReg {
			if _, err = io.CopyN(tw, tr, h.Size); err != nil {
				return err
			}
		}
	}
	if !home && (pt.Files != files || pt.Bytes != total || pt.Account && !foundHome) {
		return archiveIncomplete
	}
	if _, err := io.Copy(io.Discard, reader); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if gz != nil {
		return gz.Close()
	}
	return nil
}

func (r Repository) writePackage(ctx context.Context, pt Point, format archiveFormat, home bool, w io.Writer) error {
	if !digest.MatchString(pt.ID) || !username.MatchString(r.Name) {
		return invalid
	}
	src := "/"
	if home {
		if r.Directory != "" || !pt.files() {
			return denied
		}
		src = "/homedir"
	}
	return streamArchive(func(out io.Writer) error { return r.run(ctx, r.Work, out, "dump", pt.ID, src) }, func(in io.Reader) error {
		return packageTar(in, w, r.archiveRoot(pt, home), pt, format, home)
	})
}

// Store a single encrypted tar payload alongside the granular snapshot.
// Neither the account source nor a plaintext archive needs a second pass.
func (r Repository) storeArchive(ctx context.Context, pt Point, format archiveFormat, draft string) (*archiveInfo, error) {
	info := &archiveInfo{Source: pt.ID, Format: format}
	name := r.archiveRoot(pt, false) + "." + string(format)
	d := archiveDigest{Hash: sha256.New()}
	var output bounded
	err := streamArchive(func(out io.Writer) error {
		return r.writePackage(ctx, pt, format, false, io.MultiWriter(out, &d))
	}, func(in io.Reader) error {
		return r.runInput(ctx, r.Work, in, &output, "backup", "--quiet", "--json", "--host", r.ID, "--tag", archivePayload, "--tag", draft, "--stdin", "--stdin-filename", name)
	})
	if err != nil {
		return nil, err
	}
	var raw struct {
		ID    string `json:"snapshot_id"`
		Size  int64  `json:"total_bytes_processed"`
		Files int64  `json:"total_files_processed"`
	}
	if json.Unmarshal(output.Bytes(), &raw) != nil || !digest.MatchString(raw.ID) || raw.ID == pt.ID || raw.Files != 1 || d.size <= 0 || raw.Size != d.size {
		return nil, archiveIncomplete
	}
	info.Snapshot, info.Bytes, info.SHA256 = raw.ID, d.size, d.sum()
	if err = r.readArchive(ctx, pt, *info, io.Discard); err != nil {
		return nil, err
	}
	return info, nil
}

func (r Repository) readArchive(ctx context.Context, pt Point, a archiveInfo, w io.Writer) error {
	if !digest.MatchString(a.Snapshot) || a.Format == "" || !a.Format.valid() || !username.MatchString(r.Name) {
		return archiveIncomplete
	}
	d := archiveDigest{Hash: sha256.New()}
	name := "/" + r.archiveRoot(pt, false) + "." + string(a.Format)
	if err := r.run(ctx, r.Work, io.MultiWriter(w, &d), "dump", a.Snapshot, name); err != nil {
		return err
	}
	if a.Bytes != d.size || a.SHA256 != d.sum() {
		return archiveIncomplete
	}
	return nil
}

func (r Repository) archiveTo(ctx context.Context, pt Point, format archiveFormat, home bool, out *os.File) (string, error) {
	if format == "" || !format.valid() {
		return "", invalid
	}
	w := &guardedFile{file: out, guest: r.guest}
	name := r.archiveRoot(pt, home) + "." + string(format)
	if !home && pt.Archive != nil && pt.Archive.Format == format {
		if err := checkSpace(r.Work, pt.Archive.Bytes); err != nil {
			return "", err
		}
		return name, r.readArchive(ctx, pt, *pt.Archive, w)
	}
	return name, r.writePackage(ctx, pt, format, home, w)
}

func (r Repository) exportArchive(ctx context.Context, pt Point, format archiveFormat) (string, error) {
	if format == "" {
		format = gzipTar
		if pt.Archive != nil {
			format = pt.Archive.Format
		}
	}
	dir, err := os.MkdirTemp(r.Work, "recovery-")
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, "package-")
	if err == nil {
		var name string
		name, err = r.archiveTo(ctx, pt, format, false, tmp)
		if err == nil {
			err = tmp.Sync()
		}
		err = errors.Join(err, tmp.Close())
		if err == nil {
			dest := filepath.Join(dir, name)
			if err = os.Rename(tmp.Name(), dest); err == nil {
				return dest, nil
			}
		}
	}
	os.RemoveAll(dir)
	return "", err
}

// An interrupted stdin stream can still leave a restic snapshot. Limit
// cleanup to unpublished objects of this capture. Never forget by policy.
func (r Repository) discardArchiveDraft(parent context.Context, tag string) error {
	nonce, ok := strings.CutPrefix(tag, "tb-build:")
	if !ok || !digest.MatchString(nonce) {
		return invalid
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
	defer cancel()
	var out bounded
	if err := r.run(ctx, r.Work, &out, "snapshots", "--json", "--host", r.ID, "--tag", tag); err != nil {
		return err
	}
	var drafts []struct {
		ID, Hostname string
		Tags         []string
	}
	if json.Unmarshal(out.Bytes(), &drafts) != nil || len(drafts) > 2 {
		return invalid
	}
	args := []string{"forget"}
	for _, d := range drafts {
		if d.Hostname != r.ID || !digest.MatchString(d.ID) || !slices.Contains(d.Tags, tag) || slices.Contains(d.Tags, "ready") {
			return denied
		}
		args = append(args, d.ID)
	}
	if len(args) == 1 {
		return nil
	}
	return r.run(ctx, r.Work, nil, args...)
}
