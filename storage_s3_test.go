package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestObjectLocations(t *testing.T) {
	for raw, want := range map[string]string{
		"s3:https://storage.example.test/bucket/backup/site": "backup/site/",
		"s3:storage.example.test/bucket/backup":              "backup/",
		"s3://storage.example.test/bucket/":                  "",
		"s3:http://127.0.0.1:19000/bucket/team":              "team/",
	} {
		loc, prefix, err := objectLocation(raw)
		if err != nil || prefix != want || loc.Path != "/bucket" {
			t.Fatal(raw, prefix, err)
		}
	}
	for _, raw := range []string{"s3:https://host", "s3:http://host/bucket", "s3:https://user@host/bucket", "s3:https://host/bucket/../escape", "s3:https://host/bucket/foo?bar=2", "s3:https://host/bucket//else", "s3:host/bucket/x%20y", "s3:https://host/bucket/dir%2Fname", "sftp:lab:bucket"} {
		if _, _, err := objectLocation(raw); err == nil {
			t.Fatal(raw)
		}
	}
}

func TestObjectPageValidation(t *testing.T) {
	good := `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>test</Name><Prefix>abc%2F</Prefix><EncodingType>url</EncodingType><IsTruncated>false</IsTruncated><KeyCount>1</KeyCount><Contents><Key>abc%2Ffile</Key><Size>12</Size></Contents></ListBucketResult>`
	page, err := readObjectList(strings.NewReader(good), "test", "abc/")
	if err != nil || len(page.Contents) != 1 || page.Contents[0].Key != "abc/file" {
		t.Fatal(err)
	}
	for _, change := range [][2]string{{"abc%2Ffile", "abc2%2Ffile"}, {"test", "other"}, {"abc%2F</Prefix>", "</Prefix>"}, {"<KeyCount>1</KeyCount>", ""}, {"<Size>12</Size>", ""}, {"12", "-1"}, {"12", "18446744073709551616"}, {"false", "true"}, {"<Contents>", "<CommonPrefixes/><Contents>"}, {"abc%2Ffile", "abc%zz"}, {"</ListBucketResult>", "</ListBucketResult><extra/>"}} {
		raw := strings.Replace(good, change[0], change[1], 1)
		if _, err := readObjectList(strings.NewReader(raw), "test", "abc/"); err != capacityUnavailable {
			t.Fatal(change)
		}
	}
}

func TestEmptyObjectPrefix(t *testing.T) {
	const empty = "<ListBucketResult><Name>test</Name><Prefix>new/</Prefix><IsTruncated>false</IsTruncated></ListBucketResult>"
	page, err := readObjectList(strings.NewReader(empty), "test", "new/")
	if err != nil || len(page.Contents) != 0 {
		t.Fatal("empty prefix", err)
	}
	if _, err = readObjectList(strings.NewReader(strings.Replace(empty, "false", "true", 1)), "test", "new/"); err == nil {
		t.Fatal("incomplete empty page")
	}
}

func TestObjectPagination(t *testing.T) {
	var requests atomic.Int32
	secret, session := token(), token()
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/bucket" || q.Get("prefix") != "tenant/" || q.Get("list-type") != "2" || q.Get("max-keys") != "1000" ||
			!strings.Contains(r.Header.Get("Authorization"), "/eu-west-1/s3/aws4_request") || r.Header.Get("X-Amz-Security-Token") != session || strings.Contains(r.URL.String(), secret) {
			t.Error("wrong request scope")
			w.WriteHeader(400)
			return
		}
		switch q.Get("continuation-token") {
		case "":
			fmt.Fprint(w, "<ListBucketResult><Name>bucket</Name><Prefix>tenant/</Prefix><IsTruncated>true</IsTruncated><NextContinuationToken>xyz+/=</NextContinuationToken><KeyCount>1</KeyCount><Contents><Key>tenant/a</Key><Size>23</Size></Contents></ListBucketResult>")
		case "xyz+/=":
			fmt.Fprint(w, "<ListBucketResult><Name>bucket</Name><Prefix>tenant/</Prefix><IsTruncated>false</IsTruncated><KeyCount>1</KeyCount><Contents><Key>tenant/b</Key><Size>40</Size></Contents></ListBucketResult>")
		default:
			t.Error("wrong cursor")
			w.WriteHeader(400)
		}
	}))
	defer service.Close()
	r := Repository{Account: Account{Repo: "s3:" + service.URL + "/bucket/tenant"}, Env: []string{"AWS_ACCESS_KEY_ID=" + token(), "AWS_SECRET_ACCESS_KEY=" + secret, "AWS_SESSION_TOKEN=" + session, "AWS_DEFAULT_REGION=eu-west-1"}}
	report, err := r.objectUsage(t.Context())
	if err != nil || requests.Load() != 2 || report.Used != 63 || report.Objects != 2 {
		t.Fatal(report, err)
	}
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, service.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	r.Repo = "s3:" + redirect.URL + "/bucket/tenant"
	if _, err = r.objectUsage(t.Context()); err != capacityUnavailable || requests.Load() != 2 {
		t.Fatal("followed redirect or leaked error")
	}
	r.Repo = "s3:" + service.URL + "/bucket/tenant"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = r.objectUsage(ctx); err != capacityUnavailable || requests.Load() != 2 {
		t.Fatal("ignored cancellation")
	}
	r.Env = nil
	if _, err = r.objectUsage(t.Context()); err != capacityUnavailable || requests.Load() != 2 {
		t.Fatal("sent unsigned probe")
	}
}

func TestObjectFolders(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("prefix") != "tenant/" || q.Get("delimiter") != "/" {
			w.WriteHeader(400)
			return
		}
		if q.Get("continuation-token") == "" {
			fmt.Fprint(w, "<ListBucketResult><EncodingType>url</EncodingType><IsTruncated>true</IsTruncated><NextContinuationToken>more</NextContinuationToken><Contents><Key>tenant/note</Key></Contents><CommonPrefixes><Prefix>tenant%2Falice-1%2F</Prefix></CommonPrefixes></ListBucketResult>")
			return
		}
		fmt.Fprint(w, "<ListBucketResult><IsTruncated>false</IsTruncated><CommonPrefixes><Prefix>tenant/bob/</Prefix></CommonPrefixes></ListBucketResult>")
	}))
	defer service.Close()
	store, err := Repository{Account: Account{Repo: "s3:" + service.URL + "/bucket/tenant"}, Env: []string{"AWS_ACCESS_KEY_ID=a", "AWS_SECRET_ACCESS_KEY=b"}}.openObjects()
	must(t, err)
	names, err := store.folders(t.Context())
	if err != nil || strings.Join(names, " ") != "alice-1 bob" {
		t.Fatal(names, err)
	}
}

func TestFoundNames(t *testing.T) {
	for folder, want := range map[string]string{"alice": "alice", "alice-" + token(): "alice", "alice-2": "", "thebackup-old": "", "root": "", "../x": "", "Photos": "", "rebuilt-alice-1": ""} {
		if name, ok := foundName(folder); ok != (want != "") || ok && name != want {
			t.Fatal(folder, name, ok)
		}
	}
}
