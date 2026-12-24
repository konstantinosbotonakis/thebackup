package main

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
)

// Return an opaque selector to WHM. Never accept keys, S3 version IDs or
// provider locations from the browser or a recovery request.
type setReference struct {
	ID      string
	Created time.Time
	entry   lockEntry
}
type setSummary struct {
	Created, Until time.Time
	Bytes          int64
	Objects        int
	Points         []Point
}
type lockReport struct {
	Default *lockStatus    `json:",omitempty"`
	Sets    []setReference `json:",omitempty"`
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

func (r Repository) lockedSource() (storageLimits, *objectStore, error) {
	l, err := r.objectLimits()
	if err != nil || l.Disabled {
		return l, nil, storagePaused
	}
	if backend(r.Repo) != "s3" || r.expectedID() == "" || private(r.Key, false) != nil {
		return l, nil, lockInvalid
	}
	s, err := r.openObjects()
	if err != nil || s.prefix == "" {
		return l, nil, lockInvalid
	}
	return l, s, nil
}

// Include noncurrent versions even when a delete marker hides the latest
// object. The selector binds a single version to the enrolled repository.
func (r Repository) listSets(ctx context.Context, s *objectStore) ([]setReference, error) {
	var sets []setReference
	prefix := s.prefix + protectedPrefix
	q := url.Values{"versions": {""}, "prefix": {prefix}, "max-keys": {"1000"}}
	seen := map[string]bool{}
	for range 100 {
		resp, err := s.fetch(ctx, http.MethodGet, "", q, nil, nil)
		if err != nil {
			return nil, lockInvalid
		}
		var page setVersions
		dec := xml.NewDecoder(io.LimitReader(resp.Body, 5<<20))
		ok := dec.Decode(&page) == nil && dec.Decode(new(any)) == io.EOF
		resp.Body.Close()
		if !ok || page.Name != s.endpoint.Path[1:] || page.Prefix != prefix || page.IsTruncated == nil || len(page.Versions) > 1000 {
			return nil, lockInvalid
		}
		for _, v := range page.Versions {
			name, ok := strings.CutPrefix(v.Key, prefix)
			if !ok {
				return nil, lockInvalid
			}
			if !digest.MatchString(name) || !hasVersion(v.Version) || v.Size <= 0 || v.Size > maxSetSize || v.LastModified.IsZero() {
				continue
			}
			e := lockEntry{protectedPrefix + name, v.Version, v.Size}
			id := reviewDigest([]any{r.ID, r.expectedID(), r.Repo, e})
			if seen[id] {
				return nil, lockInvalid
			}
			seen[id] = true
			sets = append(sets, setReference{id, v.LastModified, e})
		}
		if !*page.IsTruncated {
			slices.SortFunc(sets, func(a, b setReference) int {
				if !a.Created.Equal(b.Created) {
					return b.Created.Compare(a.Created)
				}
				return strings.Compare(a.ID, b.ID)
			})
			return sets, nil
		}
		if !strings.HasPrefix(page.NextKeyMarker, prefix) || len(page.NextKeyMarker) > 2048 || len(page.NextVersionIdMarker) > 1024 ||
			q.Get("key-marker") == page.NextKeyMarker && q.Get("version-id-marker") == page.NextVersionIdMarker {
			return nil, lockInvalid
		}
		q.Set("key-marker", page.NextKeyMarker)
		q.Set("version-id-marker", page.NextVersionIdMarker)
	}
	return nil, lockInvalid
}

func (s *objectStore) pinned(ctx context.Context, e lockEntry) (io.ReadCloser, error) {
	resp, err := s.fetch(ctx, http.MethodGet, e.Key, versionQuery(e.Version), nil, nil)
	if err != nil {
		return nil, lockInvalid
	}
	if resp.Header.Get("X-Amz-Version-Id") != e.Version || resp.ContentLength != e.Bytes {
		resp.Body.Close()
		return nil, lockInvalid
	}
	return resp.Body, nil
}

func (r Repository) readSet(ctx context.Context, s *objectStore, id string) (protectedSet, error) {
	if !digest.MatchString(id) {
		return protectedSet{}, invalid
	}
	sets, err := r.listSets(ctx, s)
	if err != nil {
		return protectedSet{}, err
	}
	i := slices.IndexFunc(sets, func(v setReference) bool { return v.ID == id })
	if i < 0 {
		return protectedSet{}, missing
	}
	e := sets[i].entry
	data, err := s.pinned(ctx, e)
	if err != nil {
		return protectedSet{}, err
	}
	defer data.Close()
	raw, err := io.ReadAll(io.LimitReader(data, e.Bytes+1))
	if err != nil || int64(len(raw)) != e.Bytes {
		return protectedSet{}, lockInvalid
	}
	set, err := r.openSet(e.Key, raw)
	if err != nil {
		return protectedSet{}, err
	}
	_, until, err := s.retention(ctx, e)
	if err != nil || until.Before(set.Until) {
		return protectedSet{}, lockInvalid
	}
	return set, nil
}

func (r Repository) protectedHistory(ctx context.Context, id string) (lockReport, error) {
	var report lockReport
	_, s, err := r.lockedSource()
	if err != nil {
		return report, err
	}
	defer s.client.CloseIdleConnections()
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
	if status, e := s.compliance(ctx); e == nil {
		report.Default = &status
	}
	report.Sets, err = r.listSets(ctx, s)
	return report, err
}

func (s *objectStore) restoreObject(ctx context.Context, base string, e lockEntry) error {
	body, err := s.pinned(ctx, e)
	if err != nil {
		return err
	}
	defer body.Close()
	p := filepath.Join(base, e.Key)
	if os.MkdirAll(filepath.Dir(p), 0700) != nil {
		return lockInvalid
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return lockInvalid
	}
	n, err := io.Copy(&guardedFile{file: f}, io.LimitReader(body, e.Bytes))
	err = errors.Join(err, f.Close())
	if errors.Is(err, lowSpace) {
		return lowSpace
	}
	if n != e.Bytes || err != nil {
		return lockInvalid
	}
	return nil
}

// Reconstruct into a fresh private directory. Only the exact authenticated
// file list is allowed, and no locks from the original repository are copied.
func (r Repository) withProtected(ctx context.Context, setID, pointID string, consume func(Repository, Point) error) error {
	limits, s, err := r.lockedSource()
	if err != nil {
		return err
	}
	defer s.client.CloseIdleConnections()
	set, err := r.readSet(ctx, s, setID)
	if err != nil {
		return err
	}
	if !hasPoint(set.Points, pointID) {
		return missing
	}
	if err = checkSpace(r.Work, set.Bytes); err != nil {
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
	err = processEntries(ctx, set.Entries, limits.Connections, func(ctx context.Context, e *lockEntry) error { return s.restoreObject(ctx, local.Repo, *e) })
	if err != nil {
		return err
	}
	if local.verifyIdentity(ctx) != nil || local.run(ctx, r.Work, nil, "check", "--read-data", "--no-cache", "--no-lock") != nil {
		return lockInvalid
	}
	points, err := local.readPoints(ctx, true)
	if err != nil || reviewDigest(points) != reviewDigest(set.Points) {
		return lockInvalid
	}
	p, ok := findPoint(points, pointID)
	if !ok {
		return missing
	}
	if l, err := r.objectLimits(); err != nil || l.Disabled {
		return storagePaused
	}
	return consume(local, p)
}

func protectedCommand(ctx context.Context, args []string) error {
	if len(args) < 2 {
		return invalid
	}
	a, err := loadAccount(args[1])
	if err != nil {
		return err
	}
	r, err := repository(a)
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
		r, err = r.namedCopy(args[want])
		if err != nil {
			return err
		}
	} else if len(args) != want {
		return invalid
	}
	if args[0] == "recover-locked" {
		return r.withProtected(ctx, args[2], args[3], func(local Repository, pt Point) error {
			dest, err := local.recover(ctx, pt.ID)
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
	result, err := r.protectedHistory(ctx, id)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
