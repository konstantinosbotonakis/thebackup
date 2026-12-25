package service

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"thebackup/internal/monitor"
	"thebackup/internal/system"
)

const newsFile = system.DataDir + "/server-news"

// serverNews writes to the monitor address about problems that belong to no
// job: a recovery vault that is not updated, and accounts whose files cannot be
// read. Each one gets a single message until something changes.
type serverNews struct {
	file  string
	note  newsNote
	retry time.Time
	send  func(context.Context, string) error
}

// newsNote is what somebody knows already. It survives a restart in a file of
// its own, because earlier versions have to read all the others.
type newsNote struct {
	VaultFails bool      `json:",omitempty"`
	Damaged    []string  `json:",omitempty"`
	Explained  time.Time `json:",omitzero"` // This vault failure came from Damaged.
}

// openNews starts from nothing when the file is missing or unreadable. One
// message too many is better than none.
func openNews(file string, send func(context.Context, string) error) serverNews {
	n := serverNews{file: file, send: send}
	if system.ReadPrivateJSON(file, &n.note) != nil {
		n.note = newsNote{}
	}
	return n
}

// keep works on a full disk too. Then only the running service remembers.
func (n *serverNews) keep(next newsNote) error {
	n.note = next
	if err := system.WriteJSON(n.file, next); err != nil {
		return fmt.Errorf("cannot save which messages were sent: %w", err)
	}
	return nil
}

func (n *serverNews) tell(ctx context.Context, to, text string, next newsNote, now time.Time, values ...string) error {
	if now.Before(n.retry) {
		return nil
	}
	if err := n.send(ctx, monitor.ComposeNotice(to, text, values...)); err != nil {
		n.retry = now.Add(5 * time.Minute)
		return fmt.Errorf("cannot send mail about this server: %w", err)
	}
	return n.keep(next)
}

// accounts names the ones that have no backups until somebody repairs their
// files. Whoever repaired them needs no message.
func (n *serverNews) accounts(ctx context.Context, to string, damaged []string, now time.Time) error {
	next := n.note
	next.Damaged = damaged
	switch {
	case slices.Equal(damaged, n.note.Damaged):
		return nil
	case len(damaged) == 0:
		return n.keep(next)
	case to == "":
		return nil
	}
	return n.tell(ctx, to, "mail_damaged", next, now, "{accounts}", strings.Join(damaged, "\r\n"))
}

// vault takes the time of the last attempt, or none when even that could not
// be saved. No path and no output of a command leaves the server.
func (n *serverNews) vault(ctx context.Context, to, status string, at, now time.Time) error {
	next := n.note
	saved := !at.IsZero()
	explained := saved && at.Equal(next.Explained)
	if at.IsZero() {
		at = now
	}
	moment := at.UTC().Format(time.RFC3339)
	switch {
	case status == "Failed" && len(next.Damaged) > 0:
		// The message about these accounts says so already.
		if !saved || explained {
			return nil
		}
		next.Explained = at
		return n.keep(next)
	case status == "Failed" && !next.VaultFails && !explained && to != "":
		next.VaultFails = true
		return n.tell(ctx, to, "mail_vault_failed", next, now, "{time}", moment)
	case status == "Completed" && next.VaultFails:
		next.VaultFails = false
		if to == "" {
			return n.keep(next)
		}
		return n.tell(ctx, to, "mail_vault_works", next, now, "{time}", moment)
	}
	return nil
}

// steadyLog writes a problem once, not at every look while it lasts. Numbers
// do not count, because every try uses another temporary file.
type steadyLog struct{ last string }

var digits = regexp.MustCompile(`[0-9]+`)

func (l *steadyLog) print(text string) {
	same := digits.ReplaceAllString(text, "")
	if text != "" && same != l.last {
		log.Print(text)
	}
	l.last = same
}
