package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/minio/minio-go/v7/pkg/signer"
)

var bucketName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{1,61}[a-zA-Z0-9]$`)

// Match restic path-style repositories. Never send an account's credentials
// to a panel-supplied host, a redirect or an unencrypted remote server.
func objectLocation(repo string) (*url.URL, string, error) {
	raw, ok := strings.CutPrefix(repo, "s3:")
	if !ok {
		return nil, "", invalid
	}
	explicit := strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://")
	if !explicit {
		if strings.Contains(raw, "%") {
			return nil, "", invalid
		}
		raw = "https://" + strings.TrimPrefix(raw, "//")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" ||
		u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return nil, "", invalid
	}
	bucket, dir, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	if !bucketName.MatchString(bucket) || strings.Contains(bucket, "..") || net.ParseIP(bucket) != nil {
		return nil, "", invalid
	}
	if dir == "/" {
		return nil, "", invalid
	}
	dir = strings.TrimSuffix(dir, "/")
	if dir != "" {
		if path.Clean(dir) != dir || dir == "." || dir == ".." || strings.HasPrefix(dir, "/") || strings.HasPrefix(dir, "../") || strings.ContainsAny(dir, "\r\n\x00") {
			return nil, "", invalid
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
		return page, capacityUnavailable
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	if dec.Decode(&page) != nil || dec.Decode(new(any)) != io.EOF || page.Name != bucket || page.IsTruncated == nil ||
		!page.validCount() || len(page.Contents) > 1000 || len(page.CommonPrefixes) > 0 ||
		*page.IsTruncated != (page.NextContinuationToken != "") || *page.IsTruncated && len(page.Contents) == 0 || len(page.NextContinuationToken) > 8192 {
		return page, capacityUnavailable
	}
	switch page.EncodingType {
	case "url":
		if page.Prefix, err = url.PathUnescape(page.Prefix); err != nil {
			return page, capacityUnavailable
		}
	case "":
	default:
		return page, capacityUnavailable
	}
	if page.Prefix != prefix {
		return page, capacityUnavailable
	}
	for i, item := range page.Contents {
		key := item.Key
		if page.EncodingType == "url" {
			key, err = url.PathUnescape(key)
		}
		if err != nil || key == "" || !strings.HasPrefix(key, prefix) || item.Size == nil {
			return page, capacityUnavailable
		}
		page.Contents[i].Key = key
	}
	return page, nil
}

// Count current objects in one repository prefix. Historical versions and
// incomplete multipart uploads are deliberately outside this measurement.
func (r Repository) objectUsage(ctx context.Context) (capacityReport, error) {
	var result capacityReport
	endpoint, prefix, err := objectLocation(r.Repo)
	if err != nil {
		return result, capacityUnavailable
	}
	env := map[string]string{}
	for _, line := range r.Env {
		k, v, _ := strings.Cut(line, "=")
		if strings.HasPrefix(k, "AWS_") {
			env[k] = v
		}
	}
	access, secret := env["AWS_ACCESS_KEY_ID"], env["AWS_SECRET_ACCESS_KEY"]
	if access == "" || secret == "" {
		return result, capacityUnavailable
	}
	region := env["AWS_DEFAULT_REGION"]
	if region == "" {
		region = "us-east-1"
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	transport := &http.Transport{DisableCompression: true, MaxResponseHeaderBytes: 64 << 10, ResponseHeaderTimeout: 15 * time.Second, TLSHandshakeTimeout: 10 * time.Second}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	query := url.Values{"list-type": {"2"}, "encoding-type": {"url"}, "prefix": {prefix}, "max-keys": {"1000"}}
	empty := sha256.Sum256(nil)
	last := ""
	for range 1000 {
		endpoint.RawQuery = query.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			return capacityReport{}, capacityUnavailable
		}
		req.Header.Set("X-Amz-Content-Sha256", hex.EncodeToString(empty[:]))
		response, err := client.Do(signer.SignV4(*req, access, secret, env["AWS_SESSION_TOKEN"], region))
		if err != nil {
			return capacityReport{}, capacityUnavailable
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			return capacityReport{}, capacityUnavailable
		}
		page, err := readObjectList(response.Body, endpoint.Path[1:], prefix)
		response.Body.Close()
		if err != nil {
			return capacityReport{}, capacityUnavailable
		}
		for _, item := range page.Contents {
			if item.Key <= last || *item.Size > math.MaxUint64-result.Used {
				return capacityReport{}, capacityUnavailable
			}
			last = item.Key
			result.Objects++
			result.Used += *item.Size
		}
		if !*page.IsTruncated {
			return result, nil
		}
		if query.Get("continuation-token") == page.NextContinuationToken {
			return capacityReport{}, capacityUnavailable
		}
		query.Set("continuation-token", page.NextContinuationToken)
	}
	return capacityReport{}, capacityUnavailable
}
