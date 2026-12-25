package service

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// Everything a customer or reseller can start. Add an action here only after
// checking what its handler does for a stranger, a neighbour and a reseller.
var forAccounts = strings.Fields(`
	list status backup cancel browse compare copy download downloadArchive previewFiles fileReview applyFiles undoFiles
	mailboxes prepareMail mailReview mailMessages restoreMail mailboxReview restoreMailbox undoMailbox
	forwardReview restoreForwarders forwardUndoReview undoForwarders routingReview restoreMailRules routingUndoReview undoMailRules
	databases downloadDatabase restoreDatabase databaseSwapReview restoreDatabaseInPlace databaseUndoReview undoDatabase
	databaseUsers dbUserReview restoreDBUser dbUserUndoReview undoDBUser
	zones dnsReview restoreDNS undoDNS cronReview restoreCron undoCron sslSites sslReview restoreSSL undoSSL ftpReview restoreFTP undoFTP`)

func TestActionAudience(t *testing.T) {
	var open []string
	for name, a := range actions {
		if a.run == nil {
			t.Errorf("%s has no handler", name)
		}
		if a.who == accounts {
			open = append(open, name)
		}
	}
	slices.Sort(open)
	want := slices.Sorted(slices.Values(forAccounts))
	if !slices.Equal(open, want) {
		t.Fatalf("actions for accounts changed:\n got %v\nwant %v", open, want)
	}
	alice := &Tenant{repo: storage.Repository{Account: account.Account{ID: system.Token(), Identity: account.Identity{Name: "alice", UID: 1001}}}, browsing: make(chan struct{}, 1)}
	s := &Service{tenants: map[string]*Tenant{"alice": alice}, reads: make(chan struct{}, 3)}
	for name, a := range actions {
		// 1001 is the account itself, 4242 has nothing to do with it.
		for _, uid := range []uint32{1001, 4242} {
			if a.who == accounts && uid == 1001 {
				continue
			}
			if _, err := s.dispatch(t.Context(), Request{Action: name, Account: "alice"}, uid); err != refuse.Denied {
				t.Errorf("%s for user %d: %v", name, uid, err)
			}
		}
	}
	for _, uid := range []uint32{0, 1001} {
		if _, err := s.dispatch(t.Context(), Request{Action: "unknown", Account: "alice"}, uid); err == nil {
			t.Error("unknown action accepted")
		}
	}
}

// The pages must not ask for something that the service does not know.
func TestPagesUseKnownActions(t *testing.T) {
	files, err := filepath.Glob("../../panel/*.js")
	testkit.Must(t, err)
	call := regexp.MustCompile(`\b(?:api|submit|confirmTask)\(\s*"([a-zA-Z]+)"`)
	before := regexp.MustCompile(`^(mfa[A-Z]\w+|privacy|savePrivacy|acceptPrivacy)$`)
	used := map[string]bool{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		testkit.Must(t, err)
		for _, m := range call.FindAllSubmatch(data, -1) {
			name := string(m[1])
			used[name] = true
			if _, ok := actions[name]; !ok && !before.MatchString(name) {
				t.Errorf("%s asks for %s", file, name)
			}
		}
	}
	if len(used) < 60 {
		t.Fatal("the search no longer finds the calls", slices.Sorted(maps.Keys(used)))
	}
}
