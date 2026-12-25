package main

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	lockLifecycle  = refuse(http.StatusBadRequest, "Check bucket lifecycle permissions and disable automatic lifecycle rules before using Object Lock.")
	lockWindow     = refuse(http.StatusBadRequest, "An Object Lock period cannot decrease and must cover the calendar retention window plus 20%.")
	lockRequired   = refuse(http.StatusBadRequest, "S3 must confirm versioning and a default Compliance retention rule before this write.")
	lockUnverified = refuse(http.StatusBadRequest, "Object Lock could not be verified. Check the bucket policy and permissions before relying on this backup.")
	lockReview     = refuse(http.StatusBadRequest, "Confirm the Object Lock period. A saved period cannot be shortened or removed.")
	lockInvalid    = refuse(http.StatusBadRequest, "Could not verify the protected recovery set. Check the storage permissions and account key.")
)

type lockStatus struct {
	Days, Years      int
	LifecycleChecked bool
}
type bucketRetention struct {
	XMLName xml.Name `xml:"ObjectLockConfiguration"`
	Enabled string   `xml:"ObjectLockEnabled"`
	Mode    string   `xml:"Rule>DefaultRetention>Mode"`
	Days    int      `xml:"Rule>DefaultRetention>Days"`
	Years   int      `xml:"Rule>DefaultRetention>Years"`
}
type bucketVersions struct {
	XMLName xml.Name `xml:"VersioningConfiguration"`
	Status  string
}

func (s *objectStore) config(ctx context.Context, key string, value any) error {
	resp, err := s.fetch(ctx, http.MethodGet, "", url.Values{key: {""}}, nil, nil)
	if err != nil {
		return lockRequired
	}
	defer resp.Body.Close()
	dec := xml.NewDecoder(io.LimitReader(resp.Body, 65536))
	if dec.Decode(value) != nil || dec.Decode(new(any)) != io.EOF {
		return lockRequired
	}
	return nil
}
func (s *objectStore) compliance(ctx context.Context) (lockStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var cfg bucketRetention
	var version bucketVersions
	if s.config(ctx, "versioning", &version) != nil || version.Status != "Enabled" ||
		s.config(ctx, "object-lock", &cfg) != nil || cfg.Enabled != "Enabled" || cfg.Mode != "COMPLIANCE" ||
		cfg.Days < 0 || cfg.Years < 0 || (cfg.Days == 0) == (cfg.Years == 0) {
		return lockStatus{}, lockRequired
	}
	checked, err := s.lifecycle(ctx)
	if err != nil {
		return lockStatus{}, err
	}
	return lockStatus{cfg.Days, cfg.Years, checked}, nil
}

// Do not allow automatic transitions or expirations to hide dependencies.
// Some gateways have no lifecycle API. Distinguish explicit lack of support
// from access denial, which must never count as a safe configuration.
func (s *objectStore) lifecycle(ctx context.Context) (bool, error) {
	resp, err := s.request(ctx, http.MethodGet, "", url.Values{"lifecycle": {""}}, nil, nil)
	if err != nil {
		return false, lockLifecycle
	}
	defer resp.Body.Close()
	dec := xml.NewDecoder(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode == http.StatusOK {
		var config struct {
			XMLName xml.Name                  `xml:"LifecycleConfiguration"`
			Rules   []struct{ Status string } `xml:"Rule"`
		}
		if dec.Decode(&config) != nil || dec.Decode(new(any)) != io.EOF {
			return false, lockLifecycle
		}
		for _, rule := range config.Rules {
			if rule.Status != "Disabled" {
				return false, lockLifecycle
			}
		}
		return true, nil
	}
	var reply struct {
		XMLName xml.Name `xml:"Error"`
		Code    string
	}
	if dec.Decode(&reply) != nil {
		return false, lockLifecycle
	}
	if resp.StatusCode == http.StatusNotFound && reply.Code == "NoSuchLifecycleConfiguration" {
		return true, nil
	}
	if resp.StatusCode == http.StatusNotImplemented && reply.Code == "NotImplemented" {
		return false, nil
	}
	return false, lockLifecycle
}

func (r Repository) checkCompliance(ctx context.Context) (lockStatus, error) {
	s, err := r.openObjects()
	if err != nil || s.prefix == "" {
		return lockStatus{}, lockRequired
	}
	defer s.client.CloseIdleConnections()
	return s.compliance(ctx)
}

type lockEntry struct {
	Key, Version string
	Bytes        int64
}
type objectRetention struct {
	XMLName xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ Retention"`
	Mode    string
	Until   string `xml:"RetainUntilDate"`
}

func versionQuery(ver string) url.Values {
	if ver == "" {
		return nil
	}
	return url.Values{"versionId": {ver}}
}
func hasVersion(ver string) bool {
	return ver != "" && ver != "null" && len(ver) <= 1024 && !strings.ContainsAny(ver, "\r\n\x00")
}
func (s *objectStore) retention(ctx context.Context, e lockEntry) (string, time.Time, error) {
	resp, err := s.fetch(ctx, http.MethodHead, e.Key, versionQuery(e.Version), nil, nil)
	if err != nil {
		return "", time.Time{}, lockUnverified
	}
	resp.Body.Close()
	version := resp.Header.Get("X-Amz-Version-Id")
	mode := resp.Header.Get("X-Amz-Object-Lock-Mode")
	until, err := time.Parse(time.RFC3339Nano, resp.Header.Get("X-Amz-Object-Lock-Retain-Until-Date"))
	if err != nil || mode != "COMPLIANCE" || !hasVersion(version) || e.Version != "" && e.Version != version || resp.ContentLength != e.Bytes {
		return "", time.Time{}, lockUnverified
	}
	return version, until, nil
}

// Extend only the exact version we inspected. Never bypass retention,
// shorten it, change a bucket default or remove a delete marker.
func (s *objectStore) protect(ctx context.Context, e *lockEntry, until time.Time) error {
	version, existing, err := s.retention(ctx, *e)
	if err != nil {
		return err
	}
	e.Version = version
	if !existing.Before(until) {
		return nil
	}
	doc, err := xml.Marshal(objectRetention{Mode: "COMPLIANCE", Until: until.UTC().Format(time.RFC3339)})
	if err != nil {
		return lockUnverified
	}
	q := versionQuery(version)
	q.Set("retention", "")
	resp, err := s.fetch(ctx, http.MethodPut, e.Key, q, doc, http.Header{"Content-Type": {"application/xml"}})
	if err != nil {
		return lockUnverified
	}
	resp.Body.Close()
	_, actual, err := s.retention(ctx, *e)
	if err != nil || actual.Before(until) {
		return lockUnverified
	}
	return nil
}

func lockConfirmation(p storagePolicy) string {
	return "LOCK " + p.Name + " " + strconv.Itoa(p.LockDays)
}
