package storage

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

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

const (
	archivePayload = "tb-archive-data"
)

var ArchiveUnsafe = errors.New("archive contains an unsafe path, link or unsupported file")
var ArchiveIncomplete = refuse.New(http.StatusBadRequest, "archive is missing, incomplete or failed integrity verification")

type ArchiveInfo struct {
	Format         plan.ArchiveFormat
	Bytes          int64
	SHA256, Source string
	Snapshot, Tree string
}

// Both repository objects receive the same descriptor only after the
// archive has been read back. Restic preserves Original across copies.
func (a ArchiveInfo) Tag() string {
	return "tb-archive:" + string(a.Format) + ":" + strconv.FormatInt(a.Bytes, 10) + ":" + a.SHA256 + ":" + a.Source
}

func parseArchive(v string) (*ArchiveInfo, error) {
	parts := strings.Split(v, ":")
	if len(parts) != 4 {
		return nil, refuse.Invalid
	}
	n, err := strconv.ParseInt(parts[1], 10, 64)
	f := plan.ArchiveFormat(parts[0])
	if err != nil || n < 1 || strconv.FormatInt(n, 10) != parts[1] || f == "" || !f.Valid() || !system.Digest.MatchString(parts[2]) || !system.Digest.MatchString(parts[3]) {
		return nil, refuse.Invalid
	}
	return &ArchiveInfo{Format: f, Bytes: n, SHA256: parts[2], Source: parts[3]}, nil
}

func (r Repository) archiveRoot(pt Point, home bool) string {
	// cPanel only accepts a package whose name is the one inside.
	name := r.NameAt(pt.Time)
	switch {
	case home:
		return "home-" + name
	case pt.Partial:
		return "partial-" + name
	case pt.Account:
		return "cpmove-" + name
	default:
		return "directory-" + name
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

// A portable package is built from the immutable, already filtered tree.
// Never follow a symlink or accept an archive path from the browser.
func packageTar(reader io.Reader, output io.Writer, root string, pt Point, format plan.ArchiveFormat, home bool) error {
	if !system.Single(root) || !format.Valid() || format == "" {
		return refuse.Invalid
	}
	var gz *gzip.Writer
	if format == plan.GzipTar {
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
			return ArchiveIncomplete
		}
		name := strings.TrimSuffix(h.Name, "/")
		// cPanel chooses the names beside the home folder.
		if !system.SafeName(name) || !strings.HasPrefix(name, "homedir/") && !system.ValidPath(name) {
			return ArchiveUnsafe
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
			if !ok || !system.SafeName(name) {
				return ArchiveUnsafe
			}
		}
		for p := name; p != "."; p = path.Dir(p) {
			if links[p] {
				return ArchiveUnsafe
			}
		}
		h.Name = root + "/" + name
		switch h.Typeflag {
		case tar.TypeReg:
			files++
			// Restored programs never run with the rights of their owner.
			h.Mode &^= 06000
			if h.Size < 0 || h.Size > 1<<63-1-total {
				return ArchiveIncomplete
			}
			total += h.Size
		case tar.TypeDir:
			h.Name += "/"
		case tar.TypeSymlink:
			// cPanel reads the parts beside the home folder as root.
			if !system.ValidLink(h.Linkname) || pt.Account && !home && !strings.HasPrefix(name, "homedir/") {
				return ArchiveUnsafe
			}
			links[name] = true
		default:
			return ArchiveUnsafe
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
		return ArchiveIncomplete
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

func (r Repository) writePackage(ctx context.Context, pt Point, format plan.ArchiveFormat, home bool, w io.Writer) error {
	if !system.Digest.MatchString(pt.ID) || !system.Username.MatchString(r.Name) {
		return refuse.Invalid
	}
	src := "/"
	if home {
		if r.Directory != "" || !pt.HasFiles() {
			return refuse.Denied
		}
		src = "/homedir"
	}
	return streamArchive(func(out io.Writer) error { return r.Run(ctx, r.Work, out, "dump", pt.ID, src) }, func(in io.Reader) error {
		return packageTar(in, w, r.archiveRoot(pt, home), pt, format, home)
	})
}

// Store a single encrypted tar payload alongside the granular snapshot.
// Neither the account source nor a plaintext archive needs a second pass.
func (r Repository) storeArchive(ctx context.Context, pt Point, format plan.ArchiveFormat, draft string) (*ArchiveInfo, error) {
	info := &ArchiveInfo{Source: pt.ID, Format: format}
	name := r.archiveRoot(pt, false) + "." + string(format)
	d := archiveDigest{Hash: sha256.New()}
	var output system.Bounded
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
	if json.Unmarshal(output.Bytes(), &raw) != nil || !system.Digest.MatchString(raw.ID) || raw.ID == pt.ID || raw.Files != 1 || d.size <= 0 || raw.Size != d.size {
		return nil, ArchiveIncomplete
	}
	info.Snapshot, info.Bytes, info.SHA256 = raw.ID, d.size, d.sum()
	if err = r.ReadArchive(ctx, pt, *info, io.Discard); err != nil {
		return nil, err
	}
	return info, nil
}

func (r Repository) ReadArchive(ctx context.Context, pt Point, a ArchiveInfo, w io.Writer) error {
	if !system.Digest.MatchString(a.Snapshot) || a.Format == "" || !a.Format.Valid() || !system.Username.MatchString(r.Name) {
		return ArchiveIncomplete
	}
	d := archiveDigest{Hash: sha256.New()}
	name := "/" + r.archiveRoot(pt, false) + "." + string(a.Format)
	if err := r.Run(ctx, r.Work, io.MultiWriter(w, &d), "dump", a.Snapshot, name); err != nil {
		return err
	}
	if a.Bytes != d.size || a.SHA256 != d.sum() {
		return ArchiveIncomplete
	}
	return nil
}

func (r Repository) ArchiveTo(ctx context.Context, pt Point, format plan.ArchiveFormat, home bool, out *os.File) (string, error) {
	if format == "" || !format.Valid() {
		return "", refuse.Invalid
	}
	w := &system.GuardedFile{File: out, Guest: r.Guest}
	name := r.archiveRoot(pt, home) + "." + string(format)
	if !home && pt.Archive != nil && pt.Archive.Format == format {
		if err := system.CheckSpace(r.Work, pt.Archive.Bytes); err != nil {
			return "", err
		}
		return name, r.ReadArchive(ctx, pt, *pt.Archive, w)
	}
	return name, r.writePackage(ctx, pt, format, home, w)
}

func (r Repository) ExportArchive(ctx context.Context, pt Point, format plan.ArchiveFormat) (string, error) {
	if format == "" {
		format = plan.GzipTar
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
		name, err = r.ArchiveTo(ctx, pt, format, false, tmp)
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

// An interrupted or incomplete capture can still leave a restic snapshot. Limit
// cleanup to unpublished objects of this capture. Never forget by policy.
func (r Repository) discardDraft(parent context.Context, tag string) error {
	nonce, ok := strings.CutPrefix(tag, "tb-build:")
	if !ok || !system.Digest.MatchString(nonce) {
		return refuse.Invalid
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
	defer cancel()
	var out system.Bounded
	if err := r.Run(ctx, r.Work, &out, "snapshots", "--json", "--host", r.ID, "--tag", tag); err != nil {
		return err
	}
	var drafts []struct {
		ID, Hostname string
		Tags         []string
	}
	if json.Unmarshal(out.Bytes(), &drafts) != nil || len(drafts) > 2 {
		return refuse.Invalid
	}
	args := []string{"forget"}
	for _, d := range drafts {
		if d.Hostname != r.ID || !system.Digest.MatchString(d.ID) || !slices.Contains(d.Tags, tag) || slices.Contains(d.Tags, "ready") {
			return refuse.Denied
		}
		args = append(args, d.ID)
	}
	if len(args) == 1 {
		return nil
	}
	return r.Run(ctx, r.Work, nil, args...)
}
