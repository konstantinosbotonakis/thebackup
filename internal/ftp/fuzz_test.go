package ftp

import (
	"bytes"
	"strings"
	"testing"

	"thebackup/internal/account"
)

// Only the exact record of a listed login may supply a password.
func FuzzSavedPasswords(f *testing.F) {
	hash := "$6$example$" + strings.Repeat("x", 86)
	line := "team@example.test:" + hash + ":1020:1021::/home/alice/incoming:/bin/false\n"
	f.Add([]byte(line))
	f.Add([]byte(line + line))
	f.Add([]byte("team@example.test:!" + line + "alice:" + hash + ":1020:1021::/home/alice:/bin/bash\n\r\x00"))
	index := ftpIndex{1, account.Identity{Name: "alice", UID: 1020, GID: 1021, Home: "/home/alice"}, []Account{{"team@example.test", "incoming", 50}}}
	f.Fuzz(func(t *testing.T, data []byte) {
		for login, found := range index.SavedPasswords(data) {
			if login != "team@example.test" || !ftpPasswordFormat.Match(found) || bytes.ContainsAny(found, ":\n") ||
				bytes.Count(append([]byte("\n"), data...), []byte("\n"+login+":")) != 1 {
				t.Fatalf("%s: %q", login, found)
			}
		}
	})
}
