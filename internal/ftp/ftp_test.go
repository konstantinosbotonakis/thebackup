package ftp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/testkit"
)

func TestFTPIdentityAndQuota(t *testing.T) {
	if !Login("deploy.team-2@shop.test", "alice") {
		t.Fatal("valid login rejected")
	}
	for _, name := range []string{"alice", "root@shop.test", "alice@shop.test", "anonymous@shop.test", "ftp@shop.test", "alice_logs@shop.test", "bad.name.@shop.test", "u@shop.test@other.test", "u../a@shop.test", "--flags@shop.test"} {
		if Login(name, "alice") {
			t.Fatal("invalid username allowed", name)
		}
	}
	for _, folder := range []string{"", ".", "..", "/home/bob", "uploads/../bob", "mail", "etc/test", "ssl/keys", "foo//test", "x/ .hidden", "project/.ssh", "public_html\nalias", "dir\x00x", "weird\u202ename", "dir\\..\\x"} {
		if ftpFolder(folder) {
			t.Error("allowed folder", folder)
		}
	}
	for value, want := range map[string]int{"0": 0, "0.00": 0, "120.00": 120, "unlimited": 0, "250": 250} {
		if got, ok := ftpQuota(value); !ok || got != want {
			t.Fatal(value)
		}
	}
	for _, value := range []string{"-1", "0.01", "12.50", "unlimited ", "", "3 GB", "20000000000", "1e3"} {
		if _, ok := ftpQuota(value); ok {
			t.Fatal("quota converted incorrectly", value)
		}
	}
}

func TestFTPInventoryRows(t *testing.T) {
	a := account.Account{Identity: account.Identity{Name: "alice", Home: "/home/alice"}}
	yes, no := 1, 0
	row := func(login, quota string) ftpRow {
		user, _, _ := strings.Cut(login, "@")
		return ftpRow{AcctType: "sub", Login: user, ServerLogin: login, Dir: "/home/alice/web/", RelDir: "web", DiskQuota: quota, Quota: quota}
	}
	parse := func(quota *int, rows ...ftpRow) (Server, []Account, []*Account, error) {
		var s Server
		s.Supports.Quota = quota
		accounts, rounded, err := parseFTP(a, &s, rows)
		return s, accounts, rounded, err
	}
	free := row("free@shop.test", "0.00")
	free.DiskQuota = "unlimited"
	server, accounts, rounded, err := parse(&yes, ftpRow{AcctType: "main", ServerLogin: "alice"}, free, row("half@shop.test", "476.84"), row("Studio@shop.test", "10.00"), row("whole@shop.test", "120.00"))
	testkit.Must(t, err)
	if len(accounts) != 3 || accounts[0].QuotaMB != 0 || accounts[1].QuotaMB != UnknownFTPQuota || accounts[2].QuotaMB != 120 || len(rounded) != 1 || rounded[0] != &accounts[1] {
		t.Fatal(accounts, rounded)
	}
	// One login with capitals used to hide every other login.
	if !server.Reserved["studio@shop.test"] || !server.Reserved["alice"] || len(server.Reserved) != 2 {
		t.Fatal(server.Reserved)
	}
	_, accounts, rounded, err = parse(&no, row("half@shop.test", "476.84"))
	if err != nil || len(rounded) != 0 || accounts[0].QuotaMB != NoFTPQuota {
		t.Fatal(accounts, rounded, err)
	}
	wrong := row("a@shop.test", "0")
	wrong.Login = "b"
	for _, rows := range [][]ftpRow{{free, free}, {wrong}, {{AcctType: "sub"}}} {
		if _, _, _, err = parse(&yes, rows...); err != Unavailable {
			t.Fatal("accepted contradicting rows", rows)
		}
	}
}

func TestFTPArchivePasswordBinding(t *testing.T) {
	login := "team@example.test"
	idx := ftpIndex{1, account.Identity{Name: "alice", UID: 1020, GID: 1021, Home: "/home/alice"}, []Account{{login, "incoming", 50}}}
	// A synthetic format fixture. Real FTPS authentication runs only in Docker.
	fixture := "$6$example$" + strings.Repeat("x", 86)
	record := login + ":" + fixture + ":1020:1021::/home/alice/incoming:/bin/false\n"
	if string(idx.SavedPasswords([]byte(record))[login]) != fixture {
		t.Fatal("compatible record not recognized")
	}
	for _, s := range []string{record + record, record + login + ":!\n", strings.Replace(record, "1020", "1022", 1), strings.Replace(record, "1021", "1022", 1), strings.Replace(record, "incoming", "private", 1), strings.Replace(record, "$6$", "!$6$", 1), strings.Replace(record, "$6$", "$1$", 1), strings.Replace(record, "@example", "@other", 1)} {
		if len(idx.SavedPasswords([]byte(s))) != 0 {
			t.Fatal("ambiguous or mismatched credential accepted")
		}
	}
	b, err := json.Marshal(idx)
	testkit.Must(t, err)
	if bytes.Contains(b, []byte(fixture)) {
		t.Fatal("credential included in inventory")
	}
}
