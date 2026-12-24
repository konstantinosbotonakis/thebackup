package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestLocationAddress(t *testing.T) {
	keys := storageLocation{Type: "s3", Endpoint: "s3.example.com", Bucket: "backups", AccessKey: "id", SecretKey: "key"}
	with := func(edit func(*storageLocation)) storageLocation { l := keys; edit(&l); return l }
	sftp := storageLocation{Type: "sftp", Host: "box.example.com", Port: 23, User: "u1-sub2", Folder: "thebackup"}
	for _, c := range []struct {
		in   storageLocation
		want string
	}{
		{sftp, "sftp://u1-sub2@box.example.com:23/thebackup"},
		{storageLocation{Type: "sftp", Host: "box", Port: 22, User: "u", Folder: "/srv/a"}, "sftp://u@box:22//srv/a"},
		{storageLocation{Type: "sftp", Host: "-oProxyCommand=x", Port: 22, User: "u", Folder: "a"}, ""},
		{storageLocation{Type: "sftp", Host: "box", Port: 22, User: "-oX", Folder: "a"}, ""},
		{storageLocation{Type: "sftp", Host: "box", Port: 22, User: "u", Folder: "../a"}, ""},
		{storageLocation{Type: "sftp", Host: "box", Port: 22, User: "u", Folder: "a b"}, ""},
		{storageLocation{Type: "sftp", Host: "box", Port: 0, User: "u", Folder: "a"}, ""},
		{keys, "s3:https://s3.example.com/backups"},
		{with(func(l *storageLocation) { l.Endpoint = "https://s3.example.com/"; l.Folder = "a/b" }), "s3:https://s3.example.com/backups/a/b"},
		{with(func(l *storageLocation) { l.Endpoint = "http://s3.example.com" }), ""},
		{with(func(l *storageLocation) { l.Endpoint = "user:pass@s3.example.com" }), ""},
		{with(func(l *storageLocation) { l.SecretKey = "a\nB2_ACCOUNT_KEY=x" }), ""},
		{with(func(l *storageLocation) { l.SecretKey = "" }), ""},
		{with(func(l *storageLocation) { l.Bucket = "a/../b" }), ""},
		{storageLocation{Type: "local", Path: "/backup/a"}, "/backup/a"},
		{storageLocation{Type: "local", Path: "backup"}, ""},
		{storageLocation{Type: "ftp"}, ""},
	} {
		got, err := c.in.address()
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%+v: got %q, %v", c.in, got, err)
		}
	}
}

func TestCredentialsPreferAccountFile(t *testing.T) {
	r := Repository{Account: Account{Repo: "s3:https://s3.example.com/b/alice"}, Env: []string{"AWS_ACCESS_KEY_ID=own"}}
	if got := r.credentials(); !slices.Equal(got, r.Env) {
		t.Fatal(got)
	}
}

func TestBucketCheckKeepsProviderError(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "Credential=good/") {
			w.WriteHeader(403)
			fmt.Fprint(w, "<Error><Code>InvalidAccessKeyId</Code><Message>Unknown key</Message></Error>")
			return
		}
		fmt.Fprint(w, "<ListBucketResult><Name>bucket</Name><Prefix>host/</Prefix><IsTruncated>false</IsTruncated></ListBucketResult>")
	}))
	defer service.Close()
	check := func(id string) error {
		secret := token()
		r := Repository{Account: Account{Repo: "s3:" + service.URL + "/bucket/host"}, Env: objectCredentials{id, secret, "eu"}.env()}
		store, err := r.openObjects()
		must(t, err)
		err = store.verify(t.Context())
		if err != nil && strings.Contains(err.Error(), secret) {
			t.Fatal("secret in error")
		}
		return err
	}
	must(t, check("good"))
	if err := check("bad"); err == nil || !strings.Contains(err.Error(), "403 Forbidden InvalidAccessKeyId Unknown key") {
		t.Fatal(err)
	}
}

func TestKnownProvider(t *testing.T) {
	published := storageBoxHosts[0]
	for _, c := range []struct{ host, print, want string }{
		{"u1-sub2.your-storagebox.de", published, "Hetzner"},
		{"U1.Your-StorageBox.de", published, "Hetzner"},
		{"u1.your-storagebox.de", "SHA256:other", ""},
		{"u1.your-storagebox.de.example.com", published, ""},
		{"your-storagebox.de.evil", published, ""},
		{"backup.example.com", published, ""},
	} {
		if got := knownProvider(c.host, c.print); got != c.want {
			t.Errorf("%s: %q", c.host, got)
		}
	}
}
