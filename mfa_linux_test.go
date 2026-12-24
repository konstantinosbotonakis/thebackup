package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/mail"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
)

// Keep synthetic keys, codes and session tokens in memory. All payloads
// travel over pipes. A failing assertion must never print the response.
func TestFactorLinux(t *testing.T) {
	if os.Getenv("TEST_FACTOR_LAB") != "1" || os.Geteuid() != 0 {
		t.Skip("requires disposable Linux peers")
	}
	for _, p := range []string{"/.dockerenv", "/lab/store", "/lab/other"} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal("missing disposable lab")
		}
	}
	var server *exec.Cmd
	logFile, err := os.OpenFile("/lab/service.log", os.O_CREATE|os.O_WRONLY, 0600)
	must(t, err)
	defer logFile.Close()
	stop := func() {
		if server == nil {
			return
		}
		must(t, server.Process.Signal(syscall.SIGTERM))
		must(t, server.Wait())
		server = nil
	}
	defer stop()
	start := func() {
		server = exec.CommandContext(t.Context(), binary, "serve")
		server.Stderr = logFile
		must(t, server.Start())
		for i := 0; i < 200; i++ {
			if c, err := net.Dial("unix", socket); err == nil {
				c.Close()
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("daemon unavailable")
	}
	start()
	credentials := map[string]*syscall.Credential{}
	for _, name := range []string{"alice", "bob", "partner", "stranger"} {
		id, _, err := identify(name)
		must(t, err)
		credentials[name] = &syscall.Credential{Uid: id.UID, Gid: id.GID}
	}
	type reply struct {
		Result
		Security *factorView
	}
	send := func(actor, transport string, q Request, want int) reply {
		t.Helper()
		raw, err := json.Marshal(q)
		must(t, err)
		arg := "ctl"
		if transport != "" {
			arg = "panel"
		}
		cmd := exec.CommandContext(t.Context(), binary, arg)
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: credentials[actor]}
		ctype := "application/json"
		if transport != "" && q.Action == "fetch" {
			ctype = "application/x-www-form-urlencoded"
			raw = []byte(url.Values{"account": {q.Account}, "id": {q.ID}, "session": {q.Session}}.Encode())
		}
		cmd.Env = []string{"REMOTE_USER=" + actor, "SERVER_PROTOCOL=HTTP/1.1", "REQUEST_METHOD=POST", "HTTPS=on", "HTTP_HOST=lab.example", "HTTP_ORIGIN=https://lab.example", "HTTP_X_THEBACKUP=1", "REQUEST_URI=" + transport, "CONTENT_TYPE=" + ctype, fmt.Sprintf("CONTENT_LENGTH=%d", len(raw))}
		cmd.Stdin = bytes.NewReader(raw)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		body, err := cmd.Output()
		status := 200
		if transport != "" {
			must(t, err)
			msg, e := mail.ReadMessage(bufio.NewReader(bytes.NewReader(body)))
			must(t, e)
			if msg.Header.Get("Cache-Control") != "no-store" {
				t.Fatal("cacheable panel reply")
			}
			fmt.Sscanf(msg.Header.Get("Status"), "%d", &status)
			body, e = io.ReadAll(msg.Body)
			must(t, e)
		} else if err != nil {
			if _, e := fmt.Sscanf(stderr.String(), "%d", &status); e != nil {
				t.Fatal("invalid CLI status")
			}
		}
		if status != want {
			t.Fatalf("%s %s got %d expected %d", actor, q.Action, status, want)
		}
		if q.Action == "fetch" {
			if status == 200 && string(body) != "synthetic alice\n" {
				t.Fatal("wrong download")
			}
			if status != 200 && bytes.Contains(body, []byte("synthetic alice")) {
				t.Fatal("download leaked")
			}
			if transport != "" && status == 428 && !bytes.Contains(body, []byte("<!doctype html>")) {
				t.Fatal("raw challenge in download window")
			}
			return reply{}
		}
		var result reply
		if status == 200 || status == 428 {
			must(t, json.Unmarshal(body, &result))
			if status == 428 && (result.Accounts != nil || result.State != nil || (result.Security == nil) == (result.Privacy == nil) || result.Security != nil && (result.Security.Session != "" || result.Security.SetupKey != "" || len(result.Security.BackupCodes) != 0)) {
				t.Fatal("challenge disclosed private data")
			}
		}
		return result
	}
	list := Request{Action: "list"}
	send("root", "", Request{Action: "backup", Account: "alice"}, 200)
	snapshot := func() State {
		for i := 0; i < 300; i++ {
			st := send("alice", "", Request{Action: "status", Account: "alice"}, 200).State
			if len(st.Jobs) > 0 && !st.active() {
				if st.Jobs[0].State != "Completed" {
					t.Fatal("fixture job failed")
				}
				return *st
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("fixture job timed out")
		return State{}
	}
	point := snapshot().Points[0].ID
	send("alice", "", Request{Action: "download", Account: "alice", ID: point, Path: "homedir/site/index.php"}, 200)
	fetch := Request{Action: "fetch", Account: "alice", ID: snapshot().Jobs[0].ID}
	send("alice", "", fetch, 200)
	send("alice", "", Request{Action: "download", Account: "alice", ID: point, Path: "homedir/site/large.bin"}, 200)
	large := Request{Action: "fetch", Account: "alice", ID: snapshot().Jobs[0].ID}
	send("alice", "", Request{Action: "mfaBegin"}, 403)
	var secrets []string
	enroll := func(actor, path, invitation string) (string, *factorView) {
		t.Helper()
		begin := send(actor, path, Request{Action: "mfaBegin", Auth: &factorInput{Code: invitation}}, 200).Security
		if begin.QR == "" || begin.SetupKey == "" || begin.Ticket == "" {
			t.Fatal("missing setup details")
		}
		code, e := totp.GenerateCode(begin.SetupKey, time.Now())
		must(t, e)
		confirm := Request{Action: "mfaConfirm", Auth: &factorInput{Ticket: begin.Ticket, Code: code}}
		if path != "" {
			send(actor, "", confirm, 409)
		}
		done := send(actor, path, confirm, 200).Security
		if len(done.BackupCodes) != 8 || done.Session == "" || done.SetupKey != "" || !done.Verified || done.QR != "" {
			t.Fatal("incorrect confirmation")
		}
		send(actor, path, confirm, 409)
		send(actor, path, Request{Action: "mfaUnlock", Auth: &factorInput{Code: code}}, 401)
		secrets = append(secrets, begin.SetupKey, begin.Ticket, done.Session, done.BackupCodes[0])
		return begin.SetupKey, done
	}
	unlock := func(actor, path, code string, want int) *factorView {
		t.Helper()
		return send(actor, path, Request{Action: "mfaUnlock", Auth: &factorInput{Code: code}}, want).Security
	}
	const web = "/cpsess101/frontend/jupiter/thebackup/index.live.pl"
	const admin = "/cpsess102/cgi/addon_thebackup.cgi"
	cancelled := send("root", admin, Request{Action: "mfaBegin"}, 200).Security
	send("root", admin, Request{Action: "mfaCancel", Auth: &factorInput{Ticket: cancelled.Ticket}}, 200)
	send("root", admin, Request{Action: "mfaConfirm", Auth: &factorInput{Ticket: cancelled.Ticket}}, 409)
	_, root := enroll("root", admin, "")
	send("root", "", list, 428)
	send("root", admin, Request{Action: "list", Session: root.Session}, 200)
	send("root", "", Request{Action: "list", Session: root.Session}, 428)
	send("alice", "", list, 200)
	send("alice", "", Request{Action: "mfaBegin"}, 401)
	send("stranger", "", list, 403)
	config := func(path, key, mode string, cli bool) *factorView {
		t.Helper()
		status := send("root", path, Request{Action: "mfaStatus", Session: key}, 200).Security
		q := Request{Action: "mfaPolicy", Session: key, Confirmation: "root", Approval: status.Approval, Auth: &factorInput{Mode: mode, Minutes: 15, RequireCLI: cli}}
		next := send("root", path, q, 200).Security
		if next.Mode != mode || next.Session == "" || next.Session == key {
			t.Fatal("session not rotated")
		}
		return next
	}
	verifyCLI := func(code string, expected int) {
		t.Helper()
		rd, wr, e := os.Pipe()
		must(t, e)
		defer rd.Close()
		_, e = io.WriteString(wr, code+"\n")
		must(t, e)
		must(t, wr.Close())
		cmd := exec.CommandContext(t.Context(), binary, "ctl", "--code-fd", "3")
		cmd.Stdin = strings.NewReader(`{"Action":"list"}`)
		cmd.ExtraFiles = []*os.File{rd}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		body, err := cmd.Output()
		status := 200
		if err != nil {
			fmt.Sscanf(stderr.String(), "%d", &status)
		}
		if status != expected || bytes.Contains(body, []byte(code)) || strings.Contains(stderr.String(), code) || bytes.Contains(body, []byte(`"Session":`)) {
			t.Fatal("unsafe or unexpected verified CLI response", status)
		}
		if status == 200 && !bytes.Contains(body, []byte(`"Name":"alice"`)) {
			t.Fatal("missing account in verified CLI result")
		}
	}
	verifyCLI(root.BackupCodes[3], 200)
	verifyCLI(root.BackupCodes[3], 401)
	send("root", "", list, 428)
	t.Log("PASS: single-request verification via private CLI pipe with no session token returned")
	original := root
	root = config(admin, root.Session, "required", false)
	send("root", admin, Request{Action: "list", Session: original.Session}, 428)
	send("root", "", list, 200)
	send("root", admin, list, 428)
	send("root", "", Request{Action: "mfaManage"}, 428)
	send("alice", "", list, 428)
	send("partner", "", list, 428)
	send("alice", "", fetch, 428)
	send("alice", web, fetch, 428)
	send("alice", "", Request{Action: "privacy"}, 428)
	send("alice", "", Request{Action: "copy", Account: "alice", ID: point, Path: "homedir"}, 428)
	send("alice", "", Request{Action: "list", Session: root.Session}, 428)
	t.Log("PASS: optional and required enrolment, root-only automation exception, CLI and CGI gating including ready downloads")
	issue := func(path, key, target, action string) *factorView {
		t.Helper()
		management := send("root", path, Request{Action: "mfaManage", Session: key}, 200).Security
		for _, entry := range management.Targets {
			if entry.Name == target {
				q := Request{Action: action, Session: key, Target: target, Confirmation: target, Approval: entry.Approval}
				return send("root", path, q, 200).Security
			}
		}
		t.Fatal("missing eligible actor")
		return nil
	}
	grant := issue(admin, root.Session, "alice", "mfaInvite")
	send("bob", web, Request{Action: "mfaBegin", Auth: &factorInput{Code: grant.Invitation}}, 401)
	_, alice := enroll("alice", web, grant.Invitation)
	send("alice", web, Request{Action: "list", Session: alice.Session}, 200)
	send("alice", "/cpsess555/frontend/jupiter/thebackup/index.live.pl", Request{Action: "list", Session: alice.Session}, 428)
	send("alice", "", Request{Action: "list", Session: alice.Session}, 428)
	send("partner", web, Request{Action: "list", Session: alice.Session}, 428)
	send("alice", web, Request{Action: "mfaPolicy", Session: alice.Session}, 403)
	send("alice", web, Request{Action: "mfaManage", Session: alice.Session}, 403)
	fetch.Session = alice.Session
	send("alice", web, fetch, 200)
	// Pause a real transfer at the consumer. Revocation must also stop
	// the active protected stream, not just later download requests.
	large.Session = unlock("alice", "", alice.BackupCodes[5], 200).Session
	streamPayload, e := json.Marshal(large)
	must(t, e)
	stream := exec.CommandContext(t.Context(), binary, "ctl")
	stream.SysProcAttr = &syscall.SysProcAttr{Credential: credentials["alice"]}
	stream.Stdin = bytes.NewReader(streamPayload)
	var streamError bytes.Buffer
	stream.Stderr = &streamError
	out, e := stream.StdoutPipe()
	must(t, e)
	must(t, stream.Start())
	_, e = io.ReadFull(out, make([]byte, 4096))
	must(t, e)
	issue(admin, root.Session, "alice", "mfaSignOut")
	n, e := io.Copy(io.Discard, out)
	must(t, e)
	if stream.Wait() == nil || n+4096 >= 16777216 || !strings.Contains(streamError.String(), "unexpected EOF") {
		t.Fatal("transfer continued after revocation")
	}
	send("alice", "", large, 428)
	t.Logf("PASS: administrator sign-out interrupted an active 16 MiB transfer after %d bytes", n+4096)
	send("alice", web, fetch, 428)
	backup := unlock("alice", "", alice.BackupCodes[0], 200)
	unlock("alice", "", alice.BackupCodes[0], 401)
	fetch.Session = backup.Session
	send("alice", "", fetch, 200)
	send("alice", "", Request{Action: "mfaRemove", Confirmation: "alice", Session: backup.Session}, 403)
	send("alice", "", Request{Action: "mfaLock", Session: backup.Session}, 200)
	send("alice", "", fetch, 428)
	send("alice", "", Request{Action: "mfaBegin", Auth: &factorInput{Code: grant.Invitation}}, 428)
	actor := issue(admin, root.Session, "partner", "mfaInvite")
	_, partner := enroll("partner", "", actor.Invitation)
	v := send("partner", "", Request{Action: "list", Session: partner.Session}, 200)
	if len(v.Accounts) != 1 || v.Accounts[0].Name != "alice" {
		t.Fatal("reseller isolation widened")
	}
	send("partner", "", Request{Action: "status", Account: "bob", Session: partner.Session}, 403)
	t.Log("PASS: setup bound to owner and browser, replay refused, reseller isolation, recovery code and immediate session revocation")
	// An abandoned replacement flow cannot change an authenticator
	// after its authorizing session ends.
	replacementStart := send("partner", "", Request{Action: "mfaBegin", Session: partner.Session}, 200).Security
	send("partner", "", Request{Action: "mfaLock", Session: partner.Session}, 200)
	attempted, e := totp.GenerateCode(replacementStart.SetupKey, time.Now())
	must(t, e)
	send("partner", "", Request{Action: "mfaConfirm", Session: partner.Session, Auth: &factorInput{Ticket: replacementStart.Ticket, Code: attempted}}, 409)
	old := unlock("partner", "", partner.BackupCodes[0], 200)
	rotated := send("partner", "", Request{Action: "mfaCodes", Session: old.Session}, 200).Security
	send("partner", "", Request{Action: "list", Session: old.Session}, 428)
	unlock("partner", "", partner.BackupCodes[1], 401)
	unlock("partner", "", rotated.BackupCodes[0], 200)
	t.Log("PASS: locking cancelled replacement authority, recovery-code rotation revoked prior sessions and codes")

	root = config(admin, root.Session, "required", true)
	send("root", "", list, 428)
	send("alice", "", list, 428)
	if exec.Command(binary, "reset-root-mfa", "--confirm-lost-device").Run() == nil {
		t.Fatal("online reset allowed")
	}
	// Concurrent consumers of the same single-use code cannot both log in.
	payload, e := json.Marshal(Request{Action: "mfaUnlock", Auth: &factorInput{Code: original.BackupCodes[2]}})
	must(t, e)
	responses := make(chan int, 4)
	for range 4 {
		go func() {
			resp, e := call(t.Context(), bytes.NewReader(payload), "")
			if e != nil {
				responses <- 0
				return
			}
			resp.Body.Close()
			responses <- resp.StatusCode
		}()
	}
	successes := 0
	for range 4 {
		status := <-responses
		if status == 200 {
			successes++
		} else if status != 401 {
			t.Fatal("unexpected response to concurrent proofs", status)
		}
	}
	if successes != 1 {
		t.Fatal("single-use code accepted more than once")
	}
	t.Log("PASS: exactly one of four concurrent submissions consumed a recovery code")
	stop()
	start()
	send("root", admin, Request{Action: "list", Session: root.Session}, 428)
	unlock("alice", "", alice.BackupCodes[0], 401)
	recovered := unlock("alice", "", alice.BackupCodes[1], 200)
	send("alice", "", Request{Action: "list", Session: recovered.Session}, 200)
	for i := 0; i < 4; i++ {
		unlock("alice", "", "not-a-code", 401)
	}
	unlock("alice", "", "not-a-code", 429)
	stop()
	start()
	unlock("alice", "", alice.BackupCodes[2], 429)
	root = unlock("root", "", original.BackupCodes[0], 200)
	replacement := issue("", root.Session, "alice", "mfaInvite")
	_, newAlice := enroll("alice", "", replacement.Invitation)
	unlock("alice", "", alice.BackupCodes[2], 401)
	send("alice", "", Request{Action: "list", Session: newAlice.Session}, 200)
	must(t, os.WriteFile("/var/cpanel/users/alice", []byte("STARTDATE=456\nOWNER=partner\n"), 0600))
	send("alice", "", Request{Action: "list", Session: newAlice.Session}, 403)
	must(t, os.WriteFile("/var/cpanel/users/alice", []byte("STARTDATE=123\nOWNER=partner\n"), 0600))
	t.Log("PASS: restart ended sessions without resetting used backup codes or failed attempts, lost-device replacement and UID reuse enforced")
	stop()
	// Verify that no setup payload, token, or code was written to a log,
	// an activity file or an unencrypted configuration or device file.
	for _, name := range []string{configDir, dataDir, "/lab/service.log"} {
		err = filepath.WalkDir(name, func(path string, d os.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() {
				if d.Name() == "cache" {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			b, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			for _, secret := range secrets {
				if bytes.Contains(b, []byte(secret)) {
					t.Fatal("factor material persisted in plaintext")
				}
			}
			return nil
		})
		must(t, err)
	}
	must(t, exec.Command(binary, "reset-root-mfa", "--confirm-lost-device").Run())
	start()
	challenge := send("root", "", list, 428)
	if challenge.Security.Enrolled {
		t.Fatal("old admin device retained")
	}
	unlock("root", "", original.BackupCodes[1], 403)
	_, root = enroll("root", "", "")
	root = config("", root.Session, "optional", true)
	// A user with a working device cannot be silently released by the
	// pending-invitation cleanup action.
	for _, entry := range send("root", "", Request{Action: "mfaManage", Session: root.Session}, 200).Security.Targets {
		if entry.Name == "alice" {
			send("root", "", Request{Action: "mfaRelease", Target: "alice", Confirmation: "alice", Session: root.Session, Approval: entry.Approval}, 403)
		}
	}
	issue("", root.Session, "bob", "mfaInvite")
	send("bob", "", list, 428)
	issue("", root.Session, "bob", "mfaRelease")
	send("bob", "", list, 200)
	send("root", "", Request{Action: "savePrivacy", Session: root.Session, Notices: &providerNotices{Policy: "Lab only."}}, 200)
	if send("alice", "", list, 428).Security == nil {
		t.Fatal("notices appeared before identity verification")
	}
	unlockOld := unlock("alice", "", newAlice.BackupCodes[0], 200)
	notices := send("alice", "", Request{Action: "list", Session: unlockOld.Session}, 428).Privacy
	if notices == nil || notices.Policy != "Lab only." {
		t.Fatal("missing second access prompt")
	}
	send("alice", "", Request{Action: "acceptPrivacy", Session: unlockOld.Session, Approval: notices.Approval, AcknowledgePolicy: true}, 200)
	send("alice", "", Request{Action: "list", Session: unlockOld.Session}, 200)
	t.Log("PASS: verified the actor first, then privacy acknowledgement before disclosing accounts")
	send("alice", "", Request{Action: "mfaRemove", Session: unlockOld.Session, Confirmation: "alice"}, 200)
	send("alice", "", list, 200)
	send("partner", "", list, 428)
	t.Log("PASS: offline administrator recovery, optional removal, encrypted device state and no authentication material in job logs")
	// Only the disposable lab's separate storage and vault password survive.
	stop()
	vaultKey := "/lab/vault.key"
	must(t, createKey(vaultKey))
	runVault := func(action string, rest ...string) []byte {
		args := append([]string{"vault", action, "/lab/vault", vaultKey}, rest...)
		b, e := exec.CommandContext(t.Context(), binary, args...).Output()
		must(t, e)
		return b
	}
	runVault("init")
	runVault("backup")
	var points []Point
	must(t, json.Unmarshal(runVault("points"), &points))
	if len(points) != 1 {
		t.Fatal("missing vault point")
	}
	dir := strings.TrimSpace(string(runVault("recover", points[0].ID)))
	if _, e := os.Stat(filepath.Join(dir, "authenticator.key")); !os.IsNotExist(e) {
		t.Fatal("vault exported factor key")
	}
	must(t, os.Rename(configDir, "/lab/former-configuration"))
	must(t, os.Rename(dataDir, "/lab/former-state"))
	for _, p := range []string{configDir, dataDir} {
		must(t, os.Mkdir(p, 0700))
	}
	runVault("import", points[0].ID, "--confirm-empty-host")
	p, e := loadFactors(configDir)
	must(t, e)
	if p.Mode != "optional" || !p.RequireCLI || p.Bindings["partner"].Device != "" || len(p.Bindings) != 2 {
		t.Fatal("host recovery dropped policy or copied secrets")
	}
	start()
	challenge = send("root", admin, list, 428)
	if challenge.Security.Enrolled {
		t.Fatal("new host trusted an old administrator device")
	}
	_, root = enroll("root", admin, "")
	send("root", admin, Request{Action: "list", Session: root.Session}, 200)
	t.Log("PASS: vault retained protection without authenticators and required fresh administrator setup")
	stop()
	must(t, os.Chmod(filepath.Join(configDir, factorFile), 0644))
	if _, e = loadFactors(configDir); e == nil {
		t.Fatal("insecure policy accepted")
	}
}
