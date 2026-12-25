package monitor

import (
	"strings"
	"testing"
)

func TestNotice(t *testing.T) {
	mail := ComposeNotice("ops@example.test", "mail_failure", "{account}", "alice", "{time}", "2026-12-24T02:00:00Z", "{job}", "0123456789ab")
	head, body, _ := strings.Cut(mail, "\r\n\r\n")
	for _, line := range strings.Split(head, "\r\n") {
		if strings.ContainsFunc(line, func(r rune) bool { return r > 126 }) {
			t.Errorf("header is not plain ASCII: %q", line)
		}
	}
	if !strings.HasPrefix(body, "An operation for alice did not finish") || !strings.Contains(body, "Μια εργασία του λογαριασμού alice") || strings.Contains(mail, "{") {
		t.Errorf("unexpected notice: %q", mail)
	}
}
