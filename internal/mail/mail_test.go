package mail

import (
	"testing"
)

func TestMailBoundary(t *testing.T) {
	for _, s := range []string{"*@example.test", "t?st@example.test", "-A@example.test", "alice@../other", "a@b@domain.test", "demo\n@example.test", "demo@example..test", "demo@-example.test", "a/../../@example.test"} {
		if ValidMailbox(s) {
			t.Errorf("accepted %q", s)
		}
	}
	for _, s := range []string{"", "..", "-u", "a\x00b", "a/b/../inbox", "*", "INBOX.%", "inbox?", "a\nb"} {
		if SafeFolder(s) {
			t.Errorf("allowed unsafe folder %q", s)
		}
	}
	if !SafeFolder("Αρχεία/2026") || !ValidMailbox("support+returns@example.test") {
		t.Fatal("valid selection denied")
	}
	for _, p := range []string{"homedir/mail/a/../x", "mail/example.test/user", "homedir/mail/example.test/user/cur", "homedir/mail/example.test/.bad"} {
		if Address(p) != "" {
			t.Errorf("allowed %q", p)
		}
	}
}

func TestMissingMailMultiplicity(t *testing.T) {
	key := DoveMessage{GUID: "m", Size: "5"}.Signature("INBOX", ".")
	src := Index{Messages: []Message{{"INBOX", "4", key}, {"INBOX", "5", key}}}
	dst := Index{signatures: map[[32]byte]int{key: 1}}
	remaining := missingMail(src, dst)
	if len(remaining["INBOX"]) != 1 || remaining["INBOX"][0] != "5" || dst.signatures[key] != 1 {
		t.Fatal("message multiplicity changed")
	}
}
