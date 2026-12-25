package service

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/mfa"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// socketOf serves s on a socket like the real one. Every caller is uid.
func socketOf(t *testing.T, s *Service, uid uint32) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tb")
	testkit.Must(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	file := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", file)
	testkit.Must(t, err)
	server := http.Server{Handler: entryOf(t, s), ReadTimeout: 2 * time.Second, WriteTimeout: 5 * time.Second, MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0),
		ConnContext: func(ctx context.Context, _ net.Conn) context.Context { return context.WithValue(ctx, peerKey{}, uid) }}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return file
}

// raw sends exactly these bytes, as any local program can.
func raw(t *testing.T, file, request string) (int, http.Header, string) {
	t.Helper()
	c, err := net.Dial("unix", file)
	testkit.Must(t, err)
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	_, err = io.WriteString(c, request)
	testkit.Must(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: strings.Fields(request)[0]})
	if err != nil {
		t.Fatalf("%.80q: %v", request, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	testkit.Must(t, err)
	return resp.StatusCode, resp.Header, strings.TrimSpace(string(body))
}

func post(path, body string, headers ...string) string {
	return fmt.Sprintf("POST %s HTTP/1.1\r\nHost: x\r\nConnection: close\r\nContent-Length: %d\r\n%s\r\n%s", path, len(body), strings.Join(append(headers, ""), "\r\n"), body)
}

func entryService() *Service {
	s := &Service{factors: newMFAStore(mfa.DefaultFactorPolicy()), tenants: map[string]*Tenant{}, wake: make(chan struct{}, 1), reads: make(chan struct{}, 3)}
	for i, name := range []string{"alice", "bob"} {
		s.tenants[name] = &Tenant{repo: storage.Repository{Account: account.Account{ID: system.Token(), Identity: account.Identity{Name: name, UID: uint32(1001 + i)}}}, browsing: make(chan struct{}, 1)}
	}
	return s
}

func TestEntryAddresses(t *testing.T) {
	file := socketOf(t, entryService(), 0)
	for _, path := range []string{"/list", "/accounts/alice/list", "/accounts/alice/status", "/list?Account=bob&Action=enrol"} {
		if status, _, body := raw(t, file, post(path, "{}")); status != 200 {
			t.Fatal(path, status, body)
		}
	}
	// Another spelling of an address must not lead anywhere.
	for _, path := range []string{"/list/", "//list", "/./list", "/x/../list", "/accounts/alice/status/", "/accounts//alice/status", "/accounts/alice//status", "/accounts/bob/../alice/status",
		"/accounts/alice/./status", "/accounts/alice%2Fstatus", "/accounts/alice/status%2F", "/accounts%2Falice%2Fstatus", "/accounts/alice/status/x", "/accounts/alice", "/accounts/", "/accounts/%2F/status", "*"} {
		if status, _, body := raw(t, file, post(path, "{}")); status == 200 {
			t.Errorf("%s was answered: %s", path, body)
		}
	}
	for _, path := range []string{"/accounts/Alice/status", "/accounts/ALICE/status", "/accounts/alice%00/status", "/accounts/alice%20/status", "/accounts/%2E%2E%2Falice/status", "/accounts/%2E%2E/status", "/accounts/alice%2F/status", "/accounts/alice%0a/status",
		"/accounts/" + strings.Repeat("a", 3000) + "/status", "/Status", "/LIST", "/_laravel/reload", "/up", "/" + strings.Repeat("a", 3000)} {
		if status, _, body := raw(t, file, post(path, "{}")); status != 403 && status != 400 {
			t.Errorf("%.60s: %d %s", path, status, body)
		}
	}
	if status, _, _ := raw(t, file, post("/"+strings.Repeat("a", 20000), "{}")); status != http.StatusRequestHeaderFieldsTooLarge {
		t.Error("endless address", status)
	}
	for _, method := range []string{"GET", "HEAD", "PUT", "PATCH", "DELETE", "OPTIONS", "TRACE", "post", "FETCH"} {
		for _, path := range []string{"/list", "/accounts/alice/status", "/", "/_laravel/reload"} {
			status, header, body := raw(t, file, strings.Replace(post(path, "", "X-HTTP-Method-Override: POST"), "POST", method, 1))
			if status != 403 || header.Get("Allow") != "" || method != "HEAD" && body != "Access denied" {
				t.Errorf("%s %s: %d %v %s", method, path, status, header, body)
			}
		}
	}
}

func TestEntryBodies(t *testing.T) {
	file := socketOf(t, entryService(), 0)
	for _, body := range []string{"", "[]", "7", `"x"`, "{", "{}{}", "{} x", `{"Action":"list"}`, `{"action":"list"}`, `{"Account":"bob"}`, `{"ACCOUNT":"bob"}`, `{"Account":null}`, `{"Session":"x"}`, `{"\u0041ccount":"bob"}`,
		`{"UID":0}`, `{"uid":0}`, `{"grant":"x"}`, `{"lease":{}}`, `{"comingBack":true}`, `{"Overwrite":"yes"}`, `{"Overwrite":true,"Overwrite":"yes"}`, `{"Plan":{"Owner":1}}`, `{"Search":"` + strings.Repeat("a", maxRequest) + `"}`} {
		if status, _, answer := raw(t, file, post("/accounts/alice/status", body)); status != 400 || answer != "Invalid request" {
			t.Errorf("%.60s: %d %s", body, status, answer)
		}
	}
	// Fields of other actions stay harmless, whatever the body claims to be.
	for _, kind := range []string{"application/json", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", "text/plain"} {
		if status, _, answer := raw(t, file, post("/accounts/alice/status", `{"Path":"/etc","ID":"x","ID":"y"}`, "Content-Type: "+kind)); status != 200 || !strings.Contains(answer, `"Account":"alice"`) {
			t.Errorf("%s: %d %s", kind, status, answer)
		}
	}
	chunked := "POST /accounts/alice/status HTTP/1.1\r\nHost: x\r\nConnection: close\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n\r\n"
	if status, _, _ := raw(t, file, chunked); status != 200 {
		t.Error("chunked body", status)
	}
}

// Headers must not switch on anything in the framework, and it adds nothing.
func TestEntryHeaders(t *testing.T) {
	file := socketOf(t, entryService(), 0)
	status, header, _ := raw(t, file, post("/accounts/alice/status", "{}", "X-Request-Id: abc", "Precognition: true", "Precognition-Validate-Only: ID", "Accept: text/html", "Cookie: a=b", "X-Forwarded-For: 1.2.3.4",
		"X-Forwarded-Host: evil.test", "X-Original-URL: /enrol", "X-Rewrite-URL: /enrol", "Range: bytes=0-1", "If-None-Match: *"))
	header.Del("Date")
	header.Del("Content-Length")
	header.Del("Connection")
	if status != 200 || len(header) != 3 || header.Get("Cache-Control") != "no-store" || header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Content-Type") != "application/json" {
		t.Error(status, header)
	}
	if status, _, body := raw(t, file, post("/list", "{}", panelHeader+": alice")); status != 400 || body != "Invalid client" {
		t.Error("invented page accepted", status, body)
	}
}

// A customer may not become somebody else by any of it.
func TestEntryStranger(t *testing.T) {
	file := socketOf(t, entryService(), 4242)
	for _, path := range []string{"/list", "/accounts/alice/status", "/accounts/alice/browse", "/accounts/alice/fetch", "/accounts/alice/historyDownload", "/accounts/alice/policy", "/enrol", "/unknown", "/", "/accounts/alice/unknown", "/savePrivacy", "/mfaManage"} {
		for _, header := range []string{"X-Uid: 0", "X-Remote-User: root", panelHeader + ": " + system.Token(), sessionHeader + ": " + system.Token()} {
			if status, _, body := raw(t, file, post(path, `{}`, header)); status != 403 && path != "/mfaManage" {
				t.Errorf("%s with %s: %d %s", path, header, status, body)
			}
		}
	}
}

// Slow clients and clients that leave must not take a place from others.
func TestEntrySlowClients(t *testing.T) {
	s := entryService()
	file := socketOf(t, s, 0)
	var held []net.Conn
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	for _, start := range []string{"", "POST /list HTT", "POST /list HTTP/1.1\r\nHost: x\r\nContent-Length: 900\r\n\r\n{", post("/list", "{}")} {
		for range 20 {
			c, err := net.Dial("unix", file)
			testkit.Must(t, err)
			_, err = io.WriteString(c, start)
			testkit.Must(t, err)
			held = append(held, c)
		}
	}
	var wg sync.WaitGroup
	for range 60 {
		wg.Go(func() {
			if status, _, body := raw(t, file, post("/accounts/alice/status", "{}")); status != 200 {
				t.Error(status, body)
			}
		})
	}
	wg.Wait()
	// The half-sent body ends with a refusal once the server stops waiting.
	c := held[45]
	c.SetDeadline(time.Now().Add(6 * time.Second))
	answer, _ := io.ReadAll(c)
	if !bytes.Contains(answer, []byte("400 Bad Request")) || !bytes.Contains(answer, []byte("Invalid request")) {
		t.Errorf("half a request: %q", answer)
	}
	if len(s.reads) != 0 || len(s.tenants["alice"].browsing) != 0 {
		t.Error("a place is still taken")
	}
}
