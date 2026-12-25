package service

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

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/mfa"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"

	"github.com/pquerna/otp/totp"
)

// labRequest has the fields that this test sends.
type labRequest struct {
	Action, Account, Session, ID, Path string `json:",omitempty"`
	Target, Confirmation, Approval     string `json:",omitempty"`
	Auth                               *mfa.Input
	Notices                            *access.ProviderNotices
	AcknowledgePolicy                  bool
}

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
	testkit.Must(t, err)
	defer logFile.Close()
	stop := func() {
		if server == nil {
			return
		}
		testkit.Must(t, server.Process.Signal(syscall.SIGTERM))
		testkit.Must(t, server.Wait())
		server = nil
	}
	defer stop()
	start := func() {
		server = exec.CommandContext(t.Context(), system.Binary, "serve")
		server.Stderr = logFile
		testkit.Must(t, server.Start())
		for i := 0; i < 200; i++ {
			if c, err := net.Dial("unix", system.Socket); err == nil {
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
		id, _, err := account.Identify(name)
		testkit.Must(t, err)
		credentials[name] = &syscall.Credential{Uid: id.UID, Gid: id.GID}
	}
	type reply struct {
		Result
		Security *mfa.View
	}
	send := func(actor, transport string, q labRequest, want int) reply {
		t.Helper()
		raw, err := json.Marshal(q)
		testkit.Must(t, err)
		arg := "ctl"
		if transport != "" {
			arg = "panel"
		}
		cmd := exec.CommandContext(t.Context(), system.Binary, arg)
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
			testkit.Must(t, err)
			msg, e := mail.ReadMessage(bufio.NewReader(bytes.NewReader(body)))
			testkit.Must(t, e)
			if msg.Header.Get("Cache-Control") != "no-store" {
				t.Fatal("cacheable panel reply")
			}
			fmt.Sscanf(msg.Header.Get("Status"), "%d", &status)
			body, e = io.ReadAll(msg.Body)
			testkit.Must(t, e)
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
			testkit.Must(t, json.Unmarshal(body, &result))
			if status == 428 && (result.Accounts != nil || result.State != nil || (result.Security == nil) == (result.Privacy == nil) || result.Security != nil && (result.Security.Session != "" || result.Security.SetupKey != "" || len(result.Security.BackupCodes) != 0)) {
				t.Fatal("challenge disclosed private data")
			}
		}
		return result
	}
	list := labRequest{Action: "list"}
	send("root", "", labRequest{Action: "backup", Account: "alice"}, 200)
	snapshot := func() job.State {
		for i := 0; i < 300; i++ {
			st := send("alice", "", labRequest{Action: "status", Account: "alice"}, 200).State
			if len(st.Jobs) > 0 && !active(*st) {
				if st.Jobs[0].State != "Completed" {
					t.Fatal("fixture job failed")
				}
				return *st
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("fixture job timed out")
		return job.State{}
	}
	point := snapshot().Points[0].ID
	send("alice", "", labRequest{Action: "download", Account: "alice", ID: point, Path: "homedir/site/index.php"}, 200)
	fetch := labRequest{Action: "fetch", Account: "alice", ID: snapshot().Jobs[0].ID}
	send("alice", "", fetch, 200)
	send("alice", "", labRequest{Action: "download", Account: "alice", ID: point, Path: "homedir/site/large.bin"}, 200)
	large := labRequest{Action: "fetch", Account: "alice", ID: snapshot().Jobs[0].ID}
	send("alice", "", labRequest{Action: "mfaBegin"}, 403)
	var secrets []string
	enroll := func(actor, path, invitation string) (string, *mfa.View) {
		t.Helper()
		begin := send(actor, path, labRequest{Action: "mfaBegin", Auth: &mfa.Input{Code: invitation}}, 200).Security
		if begin.QR == "" || begin.SetupKey == "" || begin.Ticket == "" {
			t.Fatal("missing setup details")
		}
		code, e := totp.GenerateCode(begin.SetupKey, time.Now())
		testkit.Must(t, e)
		confirm := labRequest{Action: "mfaConfirm", Auth: &mfa.Input{Ticket: begin.Ticket, Code: code}}
		if path != "" {
			send(actor, "", confirm, 409)
		}
		done := send(actor, path, confirm, 200).Security
		if len(done.BackupCodes) != 8 || done.Session == "" || done.SetupKey != "" || !done.Verified || done.QR != "" {
			t.Fatal("incorrect confirmation")
		}
		send(actor, path, confirm, 409)
		send(actor, path, labRequest{Action: "mfaUnlock", Auth: &mfa.Input{Code: code}}, 401)
		secrets = append(secrets, begin.SetupKey, begin.Ticket, done.Session, done.BackupCodes[0])
		return begin.SetupKey, done
	}
	unlock := func(actor, path, code string, want int) *mfa.View {
		t.Helper()
		return send(actor, path, labRequest{Action: "mfaUnlock", Auth: &mfa.Input{Code: code}}, want).Security
	}
	const web = "/cpsess101/frontend/jupiter/thebackup/index.live.pl"
	const admin = "/cpsess102/cgi/addon_thebackup.cgi"
	cancelled := send("root", admin, labRequest{Action: "mfaBegin"}, 200).Security
	send("root", admin, labRequest{Action: "mfaCancel", Auth: &mfa.Input{Ticket: cancelled.Ticket}}, 200)
	send("root", admin, labRequest{Action: "mfaConfirm", Auth: &mfa.Input{Ticket: cancelled.Ticket}}, 409)
	_, root := enroll("root", admin, "")
	send("root", "", list, 428)
	send("root", admin, labRequest{Action: "list", Session: root.Session}, 200)
	send("root", "", labRequest{Action: "list", Session: root.Session}, 428)
	send("alice", "", list, 200)
	send("alice", "", labRequest{Action: "mfaBegin"}, 401)
	send("stranger", "", list, 403)
	config := func(path, key, mode string, cli bool) *mfa.View {
		t.Helper()
		status := send("root", path, labRequest{Action: "mfaStatus", Session: key}, 200).Security
		q := labRequest{Action: "mfaPolicy", Session: key, Confirmation: "root", Approval: status.Approval, Auth: &mfa.Input{Mode: mode, Minutes: 15, RequireCLI: cli}}
		next := send("root", path, q, 200).Security
		if next.Mode != mode || next.Session == "" || next.Session == key {
			t.Fatal("session not rotated")
		}
		return next
	}
	verifyCLI := func(code string, expected int) {
		t.Helper()
		rd, wr, e := os.Pipe()
		testkit.Must(t, e)
		defer rd.Close()
		_, e = io.WriteString(wr, code+"\n")
		testkit.Must(t, e)
		testkit.Must(t, wr.Close())
		cmd := exec.CommandContext(t.Context(), system.Binary, "ctl", "--code-fd", "3")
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
	send("root", admin, labRequest{Action: "list", Session: original.Session}, 428)
	send("root", "", list, 200)
	send("root", admin, list, 428)
	send("root", "", labRequest{Action: "mfaManage"}, 428)
	send("alice", "", list, 428)
	send("partner", "", list, 428)
	send("alice", "", fetch, 428)
	send("alice", web, fetch, 428)
	send("alice", "", labRequest{Action: "privacy"}, 428)
	send("alice", "", labRequest{Action: "copy", Account: "alice", ID: point, Path: "homedir"}, 428)
	send("alice", "", labRequest{Action: "list", Session: root.Session}, 428)
	t.Log("PASS: optional and required enrolment, root-only automation exception, CLI and CGI gating including ready downloads")
	issue := func(path, key, target, action string) *mfa.View {
		t.Helper()
		management := send("root", path, labRequest{Action: "mfaManage", Session: key}, 200).Security
		for _, entry := range management.Targets {
			if entry.Name == target {
				q := labRequest{Action: action, Session: key, Target: target, Confirmation: target, Approval: entry.Approval}
				return send("root", path, q, 200).Security
			}
		}
		t.Fatal("missing eligible actor")
		return nil
	}
	grant := issue(admin, root.Session, "alice", "mfaInvite")
	send("bob", web, labRequest{Action: "mfaBegin", Auth: &mfa.Input{Code: grant.Invitation}}, 401)
	_, alice := enroll("alice", web, grant.Invitation)
	send("alice", web, labRequest{Action: "list", Session: alice.Session}, 200)
	send("alice", "/cpsess555/frontend/jupiter/thebackup/index.live.pl", labRequest{Action: "list", Session: alice.Session}, 428)
	send("alice", "", labRequest{Action: "list", Session: alice.Session}, 428)
	send("partner", web, labRequest{Action: "list", Session: alice.Session}, 428)
	send("alice", web, labRequest{Action: "mfaPolicy", Session: alice.Session}, 403)
	send("alice", web, labRequest{Action: "mfaManage", Session: alice.Session}, 403)
	fetch.Session = alice.Session
	send("alice", web, fetch, 200)
	// Pause a real transfer at the consumer. Revocation must also stop
	// the active protected stream, not just later download requests.
	large.Session = unlock("alice", "", alice.BackupCodes[5], 200).Session
	streamPayload, e := json.Marshal(large)
	testkit.Must(t, e)
	stream := exec.CommandContext(t.Context(), system.Binary, "ctl")
	stream.SysProcAttr = &syscall.SysProcAttr{Credential: credentials["alice"]}
	stream.Stdin = bytes.NewReader(streamPayload)
	var streamError bytes.Buffer
	stream.Stderr = &streamError
	out, e := stream.StdoutPipe()
	testkit.Must(t, e)
	testkit.Must(t, stream.Start())
	_, e = io.ReadFull(out, make([]byte, 4096))
	testkit.Must(t, e)
	issue(admin, root.Session, "alice", "mfaSignOut")
	n, e := io.Copy(io.Discard, out)
	testkit.Must(t, e)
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
	send("alice", "", labRequest{Action: "mfaRemove", Confirmation: "alice", Session: backup.Session}, 403)
	send("alice", "", labRequest{Action: "mfaLock", Session: backup.Session}, 200)
	send("alice", "", fetch, 428)
	send("alice", "", labRequest{Action: "mfaBegin", Auth: &mfa.Input{Code: grant.Invitation}}, 428)
	actor := issue(admin, root.Session, "partner", "mfaInvite")
	_, partner := enroll("partner", "", actor.Invitation)
	v := send("partner", "", labRequest{Action: "list", Session: partner.Session}, 200)
	if len(v.Accounts) != 1 || v.Accounts[0].Name != "alice" {
		t.Fatal("reseller isolation widened")
	}
	send("partner", "", labRequest{Action: "status", Account: "bob", Session: partner.Session}, 403)
	t.Log("PASS: setup bound to owner and browser, replay refused, reseller isolation, recovery code and immediate session revocation")
	// An abandoned replacement flow cannot change an authenticator
	// after its authorizing session ends.
	replacementStart := send("partner", "", labRequest{Action: "mfaBegin", Session: partner.Session}, 200).Security
	send("partner", "", labRequest{Action: "mfaLock", Session: partner.Session}, 200)
	attempted, e := totp.GenerateCode(replacementStart.SetupKey, time.Now())
	testkit.Must(t, e)
	send("partner", "", labRequest{Action: "mfaConfirm", Session: partner.Session, Auth: &mfa.Input{Ticket: replacementStart.Ticket, Code: attempted}}, 409)
	old := unlock("partner", "", partner.BackupCodes[0], 200)
	rotated := send("partner", "", labRequest{Action: "mfaCodes", Session: old.Session}, 200).Security
	send("partner", "", labRequest{Action: "list", Session: old.Session}, 428)
	unlock("partner", "", partner.BackupCodes[1], 401)
	unlock("partner", "", rotated.BackupCodes[0], 200)
	t.Log("PASS: locking cancelled replacement authority, recovery-code rotation revoked prior sessions and codes")

	root = config(admin, root.Session, "required", true)
	send("root", "", list, 428)
	send("alice", "", list, 428)
	if exec.Command(system.Binary, "reset-root-mfa", "--confirm-lost-device").Run() == nil {
		t.Fatal("online reset allowed")
	}
	// Concurrent consumers of the same single-use code cannot both log in.
	payload, e := json.Marshal(labRequest{Action: "mfaUnlock", Auth: &mfa.Input{Code: original.BackupCodes[2]}})
	testkit.Must(t, e)
	responses := make(chan int, 4)
	for range 4 {
		go func() {
			resp, e := Call(t.Context(), bytes.NewReader(payload), "")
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
	send("root", admin, labRequest{Action: "list", Session: root.Session}, 428)
	unlock("alice", "", alice.BackupCodes[0], 401)
	recovered := unlock("alice", "", alice.BackupCodes[1], 200)
	send("alice", "", labRequest{Action: "list", Session: recovered.Session}, 200)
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
	send("alice", "", labRequest{Action: "list", Session: newAlice.Session}, 200)
	testkit.Must(t, os.WriteFile("/var/cpanel/users/alice", []byte("STARTDATE=456\nOWNER=partner\n"), 0600))
	send("alice", "", labRequest{Action: "list", Session: newAlice.Session}, 403)
	testkit.Must(t, os.WriteFile("/var/cpanel/users/alice", []byte("STARTDATE=123\nOWNER=partner\n"), 0600))
	t.Log("PASS: restart ended sessions without resetting used backup codes or failed attempts, lost-device replacement and UID reuse enforced")
	stop()
	// Verify that no setup payload, token, or code was written to a log,
	// an activity file or an unencrypted configuration or device file.
	for _, name := range []string{system.ConfigDir, system.DataDir, "/lab/service.log"} {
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
		testkit.Must(t, err)
	}
	testkit.Must(t, exec.Command(system.Binary, "reset-root-mfa", "--confirm-lost-device").Run())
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
	for _, entry := range send("root", "", labRequest{Action: "mfaManage", Session: root.Session}, 200).Security.Targets {
		if entry.Name == "alice" {
			send("root", "", labRequest{Action: "mfaRelease", Target: "alice", Confirmation: "alice", Session: root.Session, Approval: entry.Approval}, 403)
		}
	}
	issue("", root.Session, "bob", "mfaInvite")
	send("bob", "", list, 428)
	issue("", root.Session, "bob", "mfaRelease")
	send("bob", "", list, 200)
	send("root", "", labRequest{Action: "savePrivacy", Session: root.Session, Notices: &access.ProviderNotices{Policy: "Lab only."}}, 200)
	if send("alice", "", list, 428).Security == nil {
		t.Fatal("notices appeared before identity verification")
	}
	unlockOld := unlock("alice", "", newAlice.BackupCodes[0], 200)
	notices := send("alice", "", labRequest{Action: "list", Session: unlockOld.Session}, 428).Privacy
	if notices == nil || notices.Policy != "Lab only." {
		t.Fatal("missing second access prompt")
	}
	send("alice", "", labRequest{Action: "acceptPrivacy", Session: unlockOld.Session, Approval: notices.Approval, AcknowledgePolicy: true}, 200)
	send("alice", "", labRequest{Action: "list", Session: unlockOld.Session}, 200)
	t.Log("PASS: verified the actor first, then privacy acknowledgement before disclosing accounts")
	send("alice", "", labRequest{Action: "mfaRemove", Session: unlockOld.Session, Confirmation: "alice"}, 200)
	send("alice", "", list, 200)
	send("partner", "", list, 428)
	t.Log("PASS: offline administrator recovery, optional removal, encrypted device state and no authentication material in job logs")
	// Only the disposable lab's separate storage and vault password survive.
	stop()
	vaultKey := "/lab/vault.key"
	testkit.Must(t, system.CreateKey(vaultKey))
	runVault := func(action string, rest ...string) []byte {
		args := append([]string{"vault", action, "/lab/vault", vaultKey}, rest...)
		b, e := exec.CommandContext(t.Context(), system.Binary, args...).Output()
		testkit.Must(t, e)
		return b
	}
	runVault("init")
	runVault("backup")
	var points []storage.Point
	testkit.Must(t, json.Unmarshal(runVault("points"), &points))
	if len(points) != 1 {
		t.Fatal("missing vault point")
	}
	dir := strings.TrimSpace(string(runVault("recover", points[0].ID)))
	if _, e := os.Stat(filepath.Join(dir, "authenticator.key")); !os.IsNotExist(e) {
		t.Fatal("vault exported factor key")
	}
	testkit.Must(t, os.Rename(system.ConfigDir, "/lab/former-configuration"))
	testkit.Must(t, os.Rename(system.DataDir, "/lab/former-state"))
	for _, p := range []string{system.ConfigDir, system.DataDir} {
		testkit.Must(t, os.Mkdir(p, 0700))
	}
	runVault("import", points[0].ID, "--confirm-empty-host")
	p, e := mfa.LoadFactors(system.ConfigDir)
	testkit.Must(t, e)
	if p.Mode != "optional" || !p.RequireCLI || p.Bindings["partner"].Device != "" || len(p.Bindings) != 2 {
		t.Fatal("host recovery dropped policy or copied secrets")
	}
	start()
	challenge = send("root", admin, list, 428)
	if challenge.Security.Enrolled {
		t.Fatal("new host trusted an old administrator device")
	}
	_, root = enroll("root", admin, "")
	send("root", admin, labRequest{Action: "list", Session: root.Session}, 200)
	t.Log("PASS: vault retained protection without authenticators and required fresh administrator setup")
	stop()
	testkit.Must(t, os.Chmod(filepath.Join(system.ConfigDir, mfa.File), 0644))
	if _, e = mfa.LoadFactors(system.ConfigDir); e == nil {
		t.Fatal("insecure policy accepted")
	}
}
