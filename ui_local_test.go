package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInteractivePanel(t *testing.T) {
	if os.Getenv("INTERACTIVE_PANEL") != "1" {
		t.Skip("manual browser fixture")
	}
	dir := t.TempDir()
	r := Repository{Account: Account{Identity: Identity{Name: "cedarstore", UID: 1001, GID: 1001}, ID: token(), Repo: filepath.Join(dir, "repo")}, Work: dir, Restic: os.Getenv("TEST_RESTIC"), Key: filepath.Join(dir, "key")}
	must(t, os.WriteFile(r.Key, []byte(token()), 0600))
	must(t, r.run(t.Context(), dir, nil, "init"))
	src := filepath.Join(dir, "sample")
	for _, name := range []string{"public_html", "mail", "logs", "etc"} {
		must(t, os.MkdirAll(filepath.Join(src, "homedir", name), 0700))
	}
	must(t, os.WriteFile(filepath.Join(src, "homedir/public_html/index.php"), []byte("example"), 0600))
	must(t, os.Mkdir(filepath.Join(src, "mysql"), 0700))
	must(t, os.WriteFile(filepath.Join(src, "mysql/store.sql"), []byte("SELECT 1;"), 0600))
	must(t, r.backup(t.Context(), src))
	must(t, os.WriteFile(filepath.Join(src, "homedir/public_html/index.php"), []byte("updated sample"), 0600))
	must(t, r.backup(t.Context(), src))
	pts, err := r.snapshots(t.Context())
	must(t, err)
	tenant, err := openTenant(r)
	must(t, err)
	tenant.state.Points = pts
	tenant.state.Indexed = time.Now()
	tenant.state.OnDemand = true
	svc := Service{tenants: map[string]*Tenant{r.Name: tenant}, wake: make(chan struct{}, 1), reads: make(chan struct{}, 2)}
	second, err := openTenant(Repository{Account: Account{Identity: Identity{Name: "labshop", UID: 1002, GID: 1002}, ID: token(), Repo: "sftp:lab:/demo"}, Work: t.TempDir()})
	must(t, err)
	svc.tenants["labshop"] = second
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "GET" {
			panel(w, req)
			return
		}
		if req.Header.Get("X-TheBackup") != "1" {
			http.Error(w, "Invalid request", 403)
			return
		}
		var q Request
		if err := readJSON(http.MaxBytesReader(w, req.Body, 16384), &q); err != nil {
			http.Error(w, "Invalid request", 400)
			return
		}
		switch q.Action {
		case "discover":
			json.NewEncoder(w).Encode(Result{Candidates: []Candidate{{Name: "labaccount", Reseller: "labpartner"}}, Destinations: []Destination{{"local", "LOCAL"}, {"archive", "SFTP"}}})
			return
		case "enrol":
			http.Error(w, "Enrolment is disabled in this browser fixture.", 403)
			return
		}
		body, err := json.Marshal(q)
		if err != nil {
			http.Error(w, "Invalid request", 400)
			return
		}
		req.Body = io.NopCloser(bytes.NewReader(body))
		svc.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), peerKey{}, uint32(0))))
	}))
	defer server.Close()
	fmt.Println(server.URL)
	until := time.Now().Add(10 * time.Minute)
	for time.Now().Before(until) {
		if _, err := os.Stat(os.Getenv("STOP_FILE")); err == nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}
