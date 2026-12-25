package update

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestCompareVersions(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{{"0.1.0", "0.1.0", 0}, {"0.1.1", "0.1.0", 1}, {"0.2.0", "0.10.0", -1}, {"1.0.0", "0.99.99", 1}} {
		if got := compareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("%s %s: %d", tc.a, tc.b, got)
		}
	}
	if !versionTag.MatchString("v" + system.Version) {
		t.Fatal("a release cannot be named after this version")
	}
}

func TestReleaseDownload(t *testing.T) {
	body, tag := "package", "v9.8.7"
	sum := fmt.Sprintf("%x  thebackup-linux-amd64.tar.gz\n", sha256.Sum256([]byte(body)))
	mux := http.NewServeMux()
	mux.HandleFunc("/latest", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintf(w, `{"tag_name":%q,"other":1}`, tag) })
	mux.HandleFunc("/files/v9.8.7/thebackup-linux-amd64.tar.gz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) })
	mux.HandleFunc("/files/v9.8.7/thebackup-linux-amd64.tar.gz.sha256", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, sum) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	s := releaseSource{srv.URL + "/latest", srv.URL + "/files"}
	v, err := s.latest(t.Context())
	testkit.Must(t, err)
	file, err := s.download(t.Context(), t.TempDir(), v)
	testkit.Must(t, err)
	if data, err := os.ReadFile(file); err != nil || string(data) != body {
		t.Fatal(err, string(data))
	}
	body = "something else"
	if _, err = s.download(t.Context(), t.TempDir(), v); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal("accepted a different package", err)
	}
	tag = "v1/../../x"
	if _, err = s.latest(t.Context()); err == nil {
		t.Fatal("accepted a strange version name")
	}
	if _, err = s.download(t.Context(), t.TempDir(), "9.9.9"); err == nil {
		t.Fatal("accepted a missing package")
	}
}
