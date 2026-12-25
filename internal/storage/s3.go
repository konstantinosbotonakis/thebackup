package storage

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"thebackup/internal/refuse"

	"github.com/minio/minio-go/v7/pkg/signer"
)

var bucketName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{1,61}[a-zA-Z0-9]$`)

// Match restic path-style repositories. Never send an account's credentials
// to a panel-supplied host, a redirect or an unencrypted remote server.
func ObjectLocation(repo string) (*url.URL, string, error) {
	raw, ok := strings.CutPrefix(repo, "s3:")
	if !ok {
		return nil, "", refuse.Invalid
	}
	explicit := strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://")
	if !explicit {
		if strings.Contains(raw, "%") {
			return nil, "", refuse.Invalid
		}
		raw = "https://" + strings.TrimPrefix(raw, "//")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" ||
		u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return nil, "", refuse.Invalid
	}
	bucket, dir, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	if !bucketName.MatchString(bucket) || strings.Contains(bucket, "..") || net.ParseIP(bucket) != nil {
		return nil, "", refuse.Invalid
	}
	if dir == "/" {
		return nil, "", refuse.Invalid
	}
	dir = strings.TrimSuffix(dir, "/")
	if dir != "" {
		if path.Clean(dir) != dir || dir == "." || dir == ".." || strings.HasPrefix(dir, "/") || strings.HasPrefix(dir, "../") || strings.ContainsAny(dir, "\r\n\x00") {
			return nil, "", refuse.Invalid
		}
		dir += "/"
	}
	u.Path = "/" + bucket
	return u, dir, nil
}

type objectList struct {
	XMLName                                           xml.Name `xml:"ListBucketResult"`
	Name, Prefix, EncodingType, NextContinuationToken string
	IsTruncated                                       *bool
	KeyCount                                          *int
	CommonPrefixes                                    []struct{}
	Contents                                          []struct {
		Key  string
		Size *uint64
	}
}

// Some S3-compatible services omit KeyCount when it would be zero.
// Nonempty pages still need a count matching the complete response.
func (p objectList) validCount() bool {
	if p.KeyCount == nil {
		return len(p.Contents) == 0
	}
	return *p.KeyCount == len(p.Contents)
}

func readObjectList(body io.Reader, bucket, prefix string) (objectList, error) {
	const maxPage = 5 << 20
	var page objectList
	data, err := io.ReadAll(io.LimitReader(body, maxPage+1))
	if err != nil || len(data) > maxPage {
		return page, CapacityUnavailable
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	if dec.Decode(&page) != nil || dec.Decode(new(any)) != io.EOF || page.Name != bucket || page.IsTruncated == nil ||
		!page.validCount() || len(page.Contents) > 1000 || len(page.CommonPrefixes) > 0 ||
		*page.IsTruncated != (page.NextContinuationToken != "") || *page.IsTruncated && len(page.Contents) == 0 || len(page.NextContinuationToken) > 8192 {
		return page, CapacityUnavailable
	}
	switch page.EncodingType {
	case "url":
		if page.Prefix, err = url.PathUnescape(page.Prefix); err != nil {
			return page, CapacityUnavailable
		}
	case "":
	default:
		return page, CapacityUnavailable
	}
	if page.Prefix != prefix {
		return page, CapacityUnavailable
	}
	for i, item := range page.Contents {
		key := item.Key
		if page.EncodingType == "url" {
			key, err = url.PathUnescape(key)
		}
		if err != nil || key == "" || !strings.HasPrefix(key, prefix) || item.Size == nil {
			return page, CapacityUnavailable
		}
		page.Contents[i].Key = key
	}
	return page, nil
}

type objectStore struct {
	endpoint                                url.URL
	prefix, access, secret, session, region string
	Client                                  *http.Client
}

func (r Repository) OpenObjects() (*objectStore, error) {
	endpoint, prefix, err := ObjectLocation(r.Repo)
	if err != nil {
		return nil, CapacityUnavailable
	}
	env := map[string]string{}
	for _, line := range r.credentials() {
		key, value, _ := strings.Cut(line, "=")
		if strings.HasPrefix(key, "AWS_") {
			env[key] = value
		}
	}
	s := &objectStore{endpoint: *endpoint, prefix: prefix, access: env["AWS_ACCESS_KEY_ID"], secret: env["AWS_SECRET_ACCESS_KEY"], session: env["AWS_SESSION_TOKEN"], region: env["AWS_DEFAULT_REGION"]}
	if s.access == "" || s.secret == "" {
		return nil, CapacityUnavailable
	}
	if s.region == "" {
		s.region = "us-east-1"
	}
	transport := &http.Transport{DisableCompression: true, MaxResponseHeaderBytes: 64 << 10, ResponseHeaderTimeout: 15 * time.Second, TLSHandshakeTimeout: 10 * time.Second}
	s.Client = &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return s, nil
}

func (s *objectStore) send(ctx context.Context, method, key string, q url.Values, payload []byte, headers http.Header) (*http.Response, error) {
	endpoint := s.endpoint
	if key != "" {
		endpoint.Path += "/" + s.prefix + key
	}
	endpoint.RawQuery = q.Encode()
	ctx, stop := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		stop()
		return nil, err
	}
	if headers != nil {
		req.Header = headers.Clone()
	}
	sum := sha256.Sum256(payload)
	req.Header.Set("X-Amz-Content-Sha256", hex.EncodeToString(sum[:]))
	if method == http.MethodPut {
		// S3 mandates Content-MD5 for retention requests. SigV4 authenticates the request.
		checksum := md5.Sum(payload)
		req.Header.Set("Content-MD5", base64.StdEncoding.EncodeToString(checksum[:]))
	}
	resp, err := s.Client.Do(signer.SignV4(*req, s.access, s.secret, s.session, s.region))
	if err != nil {
		stop()
		return nil, err
	}
	body := &idleBody{ReadCloser: resp.Body, timer: time.AfterFunc(objectIdle, stop), stop: stop}
	body.timer.Stop()
	resp.Body = body
	return resp, nil
}

// objectIdle is how long a provider may send nothing in the middle of a file.
var objectIdle = 30 * time.Second

// idleBody ends a transfer that stands still. A slow one goes on, and so does
// one that waits for this server's disk.
type idleBody struct {
	io.ReadCloser
	timer *time.Timer
	stop  context.CancelFunc
}

func (b *idleBody) Read(p []byte) (int, error) {
	b.timer.Reset(objectIdle)
	defer b.timer.Stop()
	return b.ReadCloser.Read(p)
}

func (b *idleBody) Close() error {
	defer b.stop()
	return b.ReadCloser.Close()
}

func (s *objectStore) request(ctx context.Context, method, key string, q url.Values, body []byte, headers http.Header) (*http.Response, error) {
	response, err := s.send(ctx, method, key, q, body, headers)
	if err != nil {
		return nil, CapacityUnavailable
	}
	return response, nil
}

func (s *objectStore) Fetch(ctx context.Context, method, key string, q url.Values, body []byte, headers http.Header) (*http.Response, error) {
	resp, err := s.request(ctx, method, key, q, body, headers)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, CapacityUnavailable
	}
	return resp, nil
}

// List only current objects under this repository. Historical versions and
// incomplete multipart uploads are deliberately outside budget measurements.
func (s *objectStore) Walk(ctx context.Context, visit func(string, uint64) error) error {
	query := url.Values{"list-type": {"2"}, "encoding-type": {"url"}, "prefix": {s.prefix}, "max-keys": {"1000"}}
	last := ""
	for range 1000 {
		response, err := s.Fetch(ctx, http.MethodGet, "", query, nil, nil)
		if err != nil {
			return err
		}
		page, err := readObjectList(response.Body, s.endpoint.Path[1:], s.prefix)
		response.Body.Close()
		if err != nil {
			return err
		}
		for _, item := range page.Contents {
			if item.Key <= last {
				return CapacityUnavailable
			}
			last = item.Key
			if err = visit(strings.TrimPrefix(item.Key, s.prefix), *item.Size); err != nil {
				return err
			}
		}
		if !*page.IsTruncated {
			return nil
		}
		if query.Get("continuation-token") == page.NextContinuationToken {
			return CapacityUnavailable
		}
		query.Set("continuation-token", page.NextContinuationToken)
	}
	return CapacityUnavailable
}

// Folders lists the names directly under the prefix without their contents.
func (s *objectStore) Folders(ctx context.Context) ([]string, error) {
	query := url.Values{"list-type": {"2"}, "encoding-type": {"url"}, "prefix": {s.prefix}, "delimiter": {"/"}, "max-keys": {"1000"}}
	var names []string
	for range 100 {
		response, err := s.Fetch(ctx, http.MethodGet, "", query, nil, nil)
		if err != nil {
			return nil, err
		}
		var page struct {
			XMLName                             xml.Name `xml:"ListBucketResult"`
			EncodingType, NextContinuationToken string
			IsTruncated                         bool
			CommonPrefixes                      []struct{ Prefix string }
		}
		err = xml.NewDecoder(io.LimitReader(response.Body, 5<<20)).Decode(&page)
		response.Body.Close()
		if err != nil {
			return nil, CapacityUnavailable
		}
		for _, p := range page.CommonPrefixes {
			name := p.Prefix
			if page.EncodingType == "url" {
				if name, err = url.PathUnescape(name); err != nil {
					return nil, CapacityUnavailable
				}
			}
			name, ok := strings.CutPrefix(name, s.prefix)
			if !ok {
				return nil, CapacityUnavailable
			}
			names = append(names, strings.TrimSuffix(name, "/"))
		}
		if !page.IsTruncated {
			return names, nil
		}
		if page.NextContinuationToken == "" || query.Get("continuation-token") == page.NextContinuationToken {
			return nil, CapacityUnavailable
		}
		query.Set("continuation-token", page.NextContinuationToken)
	}
	return nil, CapacityUnavailable
}

// One listed page confirms the endpoint, bucket and credentials. Keep the
// provider's own error code, which is what an administrator needs to fix it.
func (s *objectStore) Verify(ctx context.Context) error {
	query := url.Values{"list-type": {"2"}, "encoding-type": {"url"}, "prefix": {s.prefix}, "max-keys": {"1"}}
	response, err := s.send(ctx, http.MethodGet, "", query, nil, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		var reply struct{ Code, Message string }
		xml.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&reply)
		return fmt.Errorf("%s %s %s", response.Status, reply.Code, reply.Message)
	}
	_, err = readObjectList(response.Body, s.endpoint.Path[1:], s.prefix)
	return err
}

func (r Repository) objectUsage(ctx context.Context) (CapacityReport, error) {
	s, err := r.OpenObjects()
	if err != nil {
		return CapacityReport{}, err
	}
	defer s.Client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var result CapacityReport
	err = s.Walk(ctx, func(_ string, size uint64) error {
		if size > math.MaxUint64-result.Used {
			return CapacityUnavailable
		}
		result.Objects++
		result.Used += size
		return nil
	})
	if err != nil {
		return CapacityReport{}, err
	}
	return result, nil
}
