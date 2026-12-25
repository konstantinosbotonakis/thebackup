package plan

import (
	"testing"
)

func TestNotificationRecipients(t *testing.T) {
	for _, to := range []string{"bad", "ops@example.invalid\r\nBcc: other@example.invalid", "-option@example.invalid", "a@example.invalid,b@example.invalid", "An Example <ops@example.invalid>"} {
		if ValidRecipient(to) {
			t.Errorf("accepted %q", to)
		}
	}
	if !ValidRecipient("") || !ValidRecipient("ops+backup@example.invalid") {
		t.Fatal("valid alert setting rejected")
	}
}
