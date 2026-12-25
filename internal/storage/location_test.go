package storage

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestLocationAddress(t *testing.T) {
	keys := Location{Type: "s3", Endpoint: "s3.example.com", Bucket: "backups", AccessKey: "id", SecretKey: "key"}
	with := func(edit func(*Location)) Location { l := keys; edit(&l); return l }
	sftp := Location{Type: "sftp", Host: "box.example.com", Port: 23, User: "u1-sub2", Folder: "thebackup"}
	for _, c := range []struct {
		in   Location
		want string
	}{
		{sftp, "sftp://u1-sub2@box.example.com:23/thebackup"},
		{Location{Type: "sftp", Host: "box", Port: 22, User: "u", Folder: "/srv/a"}, "sftp://u@box:22//srv/a"},
		{Location{Type: "sftp", Host: "-oProxyCommand=x", Port: 22, User: "u", Folder: "a"}, ""},
		{Location{Type: "sftp", Host: "box", Port: 22, User: "-oX", Folder: "a"}, ""},
		{Location{Type: "sftp", Host: "box", Port: 22, User: "u", Folder: "../a"}, ""},
		{Location{Type: "sftp", Host: "box", Port: 22, User: "u", Folder: "a b"}, ""},
		{Location{Type: "sftp", Host: "box", Port: 0, User: "u", Folder: "a"}, ""},
		{keys, "s3:https://s3.example.com/backups"},
		{with(func(l *Location) { l.Endpoint = "https://s3.example.com/"; l.Folder = "a/b" }), "s3:https://s3.example.com/backups/a/b"},
		{with(func(l *Location) { l.Endpoint = "http://s3.example.com" }), ""},
		{with(func(l *Location) { l.Endpoint = "user:pass@s3.example.com" }), ""},
		{with(func(l *Location) { l.SecretKey = "a\nB2_ACCOUNT_KEY=x" }), ""},
		{with(func(l *Location) { l.SecretKey = "" }), ""},
		{with(func(l *Location) { l.Bucket = "a/../b" }), ""},
		{Location{Type: "local", Path: "/backup/a"}, "/backup/a"},
		{Location{Type: "local", Path: "backup"}, ""},
		{Location{Type: "ftp"}, ""},
	} {
		got, err := c.in.Address()
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%+v: got %q, %v", c.in, got, err)
		}
	}
}

func TestCredentialsPreferAccountFile(t *testing.T) {
	r := Repository{Account: account.Account{Repo: "s3:https://s3.example.com/b/alice"}, Env: []string{"AWS_ACCESS_KEY_ID=own"}}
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
		secret := system.Token()
		r := Repository{Account: account.Account{Repo: "s3:" + service.URL + "/bucket/host"}, Env: ObjectCredentials{id, secret, "eu"}.Env()}
		store, err := r.OpenObjects()
		testkit.Must(t, err)
		err = store.Verify(t.Context())
		if err != nil && strings.Contains(err.Error(), secret) {
			t.Fatal("secret in error")
		}
		return err
	}
	testkit.Must(t, check("good"))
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
