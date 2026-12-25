package service

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/monitor"
	"thebackup/internal/testkit"
)

const newsReader = "ops@example.invalid"

// newsLab counts messages. Files of this test are not owned by root, so a
// restart hands over the note like the file does.
type newsLab struct {
	*testing.T
	serverNews
	sent    []string
	refused error
}

func newNewsLab(t *testing.T, dir ...string) *newsLab {
	l := &newsLab{T: t}
	l.serverNews = serverNews{file: filepath.Join(append(append([]string{t.TempDir()}, dir...), "server-news")...), send: func(_ context.Context, mail string) error {
		if l.refused == nil {
			l.sent = append(l.sent, mail)
		}
		return l.refused
	}}
	return l
}

func (l *newsLab) expect(step string, want int) {
	l.Helper()
	if len(l.sent) != want {
		l.Fatalf("%s: %d messages, want %d\n%q", step, len(l.sent), want, l.sent)
	}
}

var newsDay = time.Date(2026, 12, 24, 2, 30, 0, 0, time.UTC)

func TestVaultNews(t *testing.T) {
	l := newNewsLab(t)
	step := func(name, to, status string, after time.Duration, want int) {
		t.Helper()
		_ = l.vault(t.Context(), to, status, newsDay, newsDay.Add(after))
		l.expect(name, want)
	}
	step("a vault that works", newsReader, "Completed", 0, 0)
	step("nobody to tell", "", "Failed", 0, 0)
	step("the first failure", newsReader, "Failed", 0, 1)
	step("the same failure", newsReader, "Failed", time.Minute, 1)
	step("the next night", newsReader, "Failed", 24*time.Hour, 1)
	step("an update under way", newsReader, "Running", 48*time.Hour, 1)
	step("works again", newsReader, "Completed", 49*time.Hour, 2)
	step("still works", newsReader, "Completed", 72*time.Hour, 2)
	if !strings.Contains(l.sent[0], "was not updated at 2026-12-24T02:30:00Z") || !strings.Contains(l.sent[0], "δεν ενημερώθηκε (2026-12-24T02:30:00Z)") || !strings.Contains(l.sent[1], "was updated at") || !strings.HasPrefix(l.sent[1], "To: "+newsReader) {
		t.Fatalf("%q", l.sent)
	}
	l.refused = errors.New("spool is full")
	step("mail refused", newsReader, "Failed", 73*time.Hour, 2)
	l.refused = nil
	step("too early for another try", newsReader, "Failed", 73*time.Hour+time.Minute, 2)
	step("another try", newsReader, "Failed", 73*time.Hour+5*time.Minute, 3)
	step("the address is gone", "", "Completed", 74*time.Hour, 3)
	step("a new failure", newsReader, "Failed", 75*time.Hour, 4)
	// A full disk saves neither the note nor the attempt.
	l = newNewsLab(t, "missing")
	for _, s := range []struct {
		status string
		want   int
	}{{"Failed", 1}, {"Failed", 1}, {"Completed", 2}, {"Completed", 2}} {
		_ = l.vault(t.Context(), newsReader, s.status, time.Time{}, newsDay)
		l.expect(s.status+" on a full disk", s.want)
	}
}

func TestDamagedNews(t *testing.T) {
	l := newNewsLab(t)
	step := func(name, to string, damaged []string, want int) {
		t.Helper()
		testkit.Must(t, l.accounts(t.Context(), to, damaged, newsDay))
		l.expect(name, want)
	}
	step("a healthy server", newsReader, nil, 0)
	step("nobody to tell", "", []string{"alice", "bob"}, 0)
	step("two accounts", newsReader, []string{"alice", "bob"}, 1)
	step("the next start", newsReader, []string{"alice", "bob"}, 1)
	if strings.Count(l.sent[0], "\r\n\r\nalice\r\nbob\r\n\r\n") != 2 {
		t.Fatalf("both languages name them: %q", l.sent[0])
	}
	// They are why the vault fails. One message is enough, also right after the repair.
	failed := newsDay.Add(time.Hour)
	testkit.Must(t, l.vault(t.Context(), newsReader, "Failed", failed, failed))
	step("one is repaired", newsReader, []string{"bob"}, 2)
	step("all are repaired", newsReader, nil, 2)
	testkit.Must(t, l.vault(t.Context(), newsReader, "Failed", failed, failed.Add(time.Hour)))
	l.expect("the vault has not run since", 2)
	testkit.Must(t, l.vault(t.Context(), newsReader, "Failed", failed.Add(24*time.Hour), failed.Add(24*time.Hour)))
	l.expect("the vault fails for another reason", 3)
	step("damaged again", newsReader, []string{"bob"}, 4)
}

func TestNewsSurvivesRestart(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires private root-owned files in the disposable Linux suite")
	}
	l := newNewsLab(t)
	testkit.Must(t, l.accounts(t.Context(), newsReader, []string{"alice"}, newsDay))
	testkit.Must(t, l.vault(t.Context(), newsReader, "Failed", newsDay, newsDay))
	again := openNews(l.file, l.send)
	testkit.Must(t, again.accounts(t.Context(), newsReader, []string{"alice"}, newsDay))
	testkit.Must(t, again.accounts(t.Context(), newsReader, nil, newsDay))
	testkit.Must(t, again.vault(t.Context(), newsReader, "Failed", newsDay, newsDay))
	l.expect("after a restart", 1)
	testkit.Must(t, os.WriteFile(l.file, []byte("damaged"), 0600))
	again = openNews(l.file, l.send)
	testkit.Must(t, again.vault(t.Context(), newsReader, "Failed", newsDay, newsDay))
	l.expect("an unreadable note", 2)
}

func TestMonitorMailStaysOff(t *testing.T) {
	var m monitorService
	m.config = monitor.Delivery{Email: newsReader}
	if m.recipient() != "" {
		t.Fatal("wrote to the address of the old server after an import")
	}
	m.config.Frequency = "daily"
	if m.recipient() != newsReader {
		t.Fatal("no recipient")
	}
}

func TestSteadyLog(t *testing.T) {
	var out strings.Builder
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	var l steadyLog
	for _, line := range []string{"open .state-12: full", "open .state-345: full", "exit status 1", "", "", "exit status 1"} {
		l.print(line)
	}
	if got := strings.Count(out.String(), "\n"); got != 3 {
		t.Fatalf("%d lines\n%s", got, &out)
	}
}
