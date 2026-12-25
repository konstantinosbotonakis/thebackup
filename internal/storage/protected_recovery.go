package storage

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// Return an opaque selector to WHM. Never accept keys, S3 version IDs or
// provider locations from the browser or a recovery request.
type SetReference struct {
	ID      string
	Created time.Time
	Entry   LockEntry `json:"-"`
}
type setSummary struct {
	Created, Until time.Time
	Bytes          int64
	Objects        int
	Points         []Point
}
type LockReport struct {
	Default *lockStatus    `json:",omitempty"`
	Sets    []SetReference `json:",omitempty"`
	Set     *setSummary    `json:",omitempty"`
}

type setVersions struct {
	XMLName                                          xml.Name `xml:"ListVersionsResult"`
	Name, Prefix, NextKeyMarker, NextVersionIdMarker string
	IsTruncated                                      *bool
	Versions                                         []struct {
		Key          string
		Version      string `xml:"VersionId"`
		Size         int64
		LastModified time.Time
	} `xml:"Version"`
}

func (r Repository) lockedSource() (Limits, *objectStore, error) {
	l, err := r.ObjectLimits()
	if err != nil || l.Disabled {
		return l, nil, Paused
	}
	if Backend(r.Repo) != "s3" || r.ExpectedID() == "" || system.Private(r.Key, false) != nil {
		return l, nil, LockInvalid
	}
	s, err := r.OpenObjects()
	if err != nil || s.prefix == "" {
		return l, nil, LockInvalid
	}
	return l, s, nil
}

// Include noncurrent versions even when a delete marker hides the latest
// object. The selector binds a single version to the enrolled repository.
func (r Repository) listSets(ctx context.Context, s *objectStore) ([]SetReference, error) {
	var sets []SetReference
	prefix := s.prefix + ProtectedPrefix
	q := url.Values{"versions": {""}, "prefix": {prefix}, "max-keys": {"1000"}}
	seen := map[string]bool{}
	for range 100 {
		resp, err := s.Fetch(ctx, http.MethodGet, "", q, nil, nil)
		if err != nil {
			return nil, LockInvalid
		}
		var page setVersions
		dec := xml.NewDecoder(io.LimitReader(resp.Body, 5<<20))
		ok := dec.Decode(&page) == nil && dec.Decode(new(any)) == io.EOF
		resp.Body.Close()
		if !ok || page.Name != s.endpoint.Path[1:] || page.Prefix != prefix || page.IsTruncated == nil || len(page.Versions) > 1000 {
			return nil, LockInvalid
		}
		for _, v := range page.Versions {
			name, ok := strings.CutPrefix(v.Key, prefix)
			if !ok {
				return nil, LockInvalid
			}
			if !system.Digest.MatchString(name) || !HasVersion(v.Version) || v.Size <= 0 || v.Size > maxSetSize || v.LastModified.IsZero() {
				continue
			}
			e := LockEntry{ProtectedPrefix + name, v.Version, v.Size}
			id := system.ReviewDigest([]any{r.ID, r.ExpectedID(), r.Repo, e})
			if seen[id] {
				return nil, LockInvalid
			}
			seen[id] = true
			sets = append(sets, SetReference{id, v.LastModified, e})
		}
		if !*page.IsTruncated {
			slices.SortFunc(sets, func(a, b SetReference) int {
				if !a.Created.Equal(b.Created) {
					return b.Created.Compare(a.Created)
				}
				return strings.Compare(a.ID, b.ID)
			})
			return sets, nil
		}
		if !strings.HasPrefix(page.NextKeyMarker, prefix) || len(page.NextKeyMarker) > 2048 || len(page.NextVersionIdMarker) > 1024 ||
			q.Get("key-marker") == page.NextKeyMarker && q.Get("version-id-marker") == page.NextVersionIdMarker {
			return nil, LockInvalid
		}
		q.Set("key-marker", page.NextKeyMarker)
		q.Set("version-id-marker", page.NextVersionIdMarker)
	}
	return nil, LockInvalid
}

func (s *objectStore) pinned(ctx context.Context, e LockEntry) (io.ReadCloser, error) {
	resp, err := s.Fetch(ctx, http.MethodGet, e.Key, versionQuery(e.Version), nil, nil)
	if err != nil {
		return nil, LockInvalid
	}
	if resp.Header.Get("X-Amz-Version-Id") != e.Version || resp.ContentLength != e.Bytes {
		resp.Body.Close()
		return nil, LockInvalid
	}
	return resp.Body, nil
}

func (r Repository) readSet(ctx context.Context, s *objectStore, id string) (ProtectedSet, error) {
	if !system.Digest.MatchString(id) {
		return ProtectedSet{}, refuse.Invalid
	}
	sets, err := r.listSets(ctx, s)
	if err != nil {
		return ProtectedSet{}, err
	}
	i := slices.IndexFunc(sets, func(v SetReference) bool { return v.ID == id })
	if i < 0 {
		return ProtectedSet{}, refuse.Missing
	}
	e := sets[i].Entry
	data, err := s.pinned(ctx, e)
	if err != nil {
		return ProtectedSet{}, err
	}
	defer data.Close()
	raw, err := io.ReadAll(io.LimitReader(data, e.Bytes+1))
	if err != nil || int64(len(raw)) != e.Bytes {
		return ProtectedSet{}, LockInvalid
	}
	set, err := r.OpenSet(e.Key, raw)
	if err != nil {
		return ProtectedSet{}, err
	}
	_, until, err := s.retention(ctx, e)
	if err != nil || until.Before(set.Until) {
		return ProtectedSet{}, LockInvalid
	}
	return set, nil
}

func (r Repository) ProtectedHistory(ctx context.Context, id string) (LockReport, error) {
	var report LockReport
	_, s, err := r.lockedSource()
	if err != nil {
		return report, err
	}
	defer s.Client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if id != "" {
		set, err := r.readSet(ctx, s, id)
		if err != nil {
			return report, err
		}
		report.Set = &setSummary{set.Created, set.Until, set.Bytes, len(set.Entries), set.Points}
		return report, nil
	}
	// Recovery credentials can read historical versions even if they can
	// no longer inspect bucket defaults. Never claim these are confirmed.
	if status, e := s.Compliance(ctx); e == nil {
		report.Default = &status
	}
	report.Sets, err = r.listSets(ctx, s)
	return report, err
}

func (s *objectStore) restoreObject(ctx context.Context, base string, e LockEntry) error {
	body, err := s.pinned(ctx, e)
	if err != nil {
		return err
	}
	defer body.Close()
	p := filepath.Join(base, e.Key)
	if os.MkdirAll(filepath.Dir(p), 0700) != nil {
		return LockInvalid
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return LockInvalid
	}
	n, err := io.Copy(&system.GuardedFile{File: f}, io.LimitReader(body, e.Bytes))
	err = errors.Join(err, f.Close())
	if errors.Is(err, refuse.LowSpace) {
		return refuse.LowSpace
	}
	if n != e.Bytes || err != nil {
		return LockInvalid
	}
	return nil
}

// Reconstruct into a fresh private directory. Only the exact authenticated
// file list is allowed, and no locks from the original repository are copied.
func (r Repository) WithProtected(ctx context.Context, setID, pointID string, consume func(Repository, Point) error) error {
	limits, s, err := r.lockedSource()
	if err != nil {
		return err
	}
	defer s.Client.CloseIdleConnections()
	set, err := r.readSet(ctx, s, setID)
	if err != nil {
		return err
	}
	if !HasPoint(set.Points, pointID) {
		return refuse.Missing
	}
	if err = system.CheckSpace(r.Work, set.Bytes); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(r.Work, "s3restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	local := r
	local.Repo = filepath.Join(staging, "repo")
	local.Env = nil
	if err = os.MkdirAll(filepath.Join(local.Repo, "locks"), 0700); err != nil {
		return err
	}
	err = ProcessEntries(ctx, set.Entries, limits.Connections, func(ctx context.Context, e *LockEntry) error { return s.restoreObject(ctx, local.Repo, *e) })
	if err != nil {
		return err
	}
	if local.VerifyIdentity(ctx) != nil || local.Run(ctx, r.Work, nil, "check", "--read-data", "--no-cache", "--no-lock") != nil {
		return LockInvalid
	}
	points, err := local.ReadPoints(ctx, true)
	if err != nil || system.ReviewDigest(points) != system.ReviewDigest(set.Points) {
		return LockInvalid
	}
	p, ok := FindPoint(points, pointID)
	if !ok {
		return refuse.Missing
	}
	if l, err := r.ObjectLimits(); err != nil || l.Disabled {
		return Paused
	}
	return consume(local, p)
}

func ProtectedCommand(ctx context.Context, args []string) error {
	if len(args) < 2 {
		return refuse.Invalid
	}
	a, err := account.LoadAccount(args[1])
	if err != nil {
		return err
	}
	r, err := For(a)
	if err != nil {
		return err
	}
	want := 4
	if args[0] == "locked-sets" {
		want = 2
	}
	if args[0] == "locked-points" {
		want = 3
	}
	if len(args) == want+1 {
		r, err = r.NamedCopy(args[want])
		if err != nil {
			return err
		}
	} else if len(args) != want {
		return refuse.Invalid
	}
	if args[0] == "recover-locked" {
		return r.WithProtected(ctx, args[2], args[3], func(local Repository, pt Point) error {
			dest, err := local.Recover(ctx, pt.ID)
			if err == nil {
				fmt.Println(dest)
			}
			return err
		})
	}
	id := ""
	if args[0] == "locked-points" {
		id = args[2]
	}
	result, err := r.ProtectedHistory(ctx, id)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
