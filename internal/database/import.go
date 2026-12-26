package database

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"

	"thebackup/internal/system"
)

var (
	ImportParts   = errors.New("A part of the backup needs more rights than a restore has, such as a view, a trigger, an event or a stored program. Download the backup and import it in phpMyAdmin.")
	ImportUnknown = errors.New("The backup uses a character set or table type that this database server does not know. It may come from another version.")
	ImportLost    = errors.New("The database server closed the connection during the restore. Try again. If that does not help, one record is larger than the server accepts.")
	ImportFull    = errors.New("The disk of the database server is almost full, so the restore stopped. Delete the incomplete database and free some space.")
	ImportRefused = errors.New("The database server refused a part of the backup. The number of the error is in the service log.")
	ImportCut     = errors.New("The backup of this database stops in the middle, for example at a table that was already damaged. The new database is incomplete. Try another recovery point.")
)

// Problems are the reasons that a person can do something about.
var Problems = []error{ImportFull, ImportParts, ImportUnknown, ImportLost, ImportRefused, ImportCut, PostgresExtension, SwapParts, SwapTooLarge, SwapUnreadable}

var mysqlError = regexp.MustCompile(`(?m)^ERROR (\d+) \(\w+\)(?: at line (\d+))?`)

// explainMySQL keeps the number and the line. The rest of the message can quote
// data of the account.
func explainMySQL(message []byte) error {
	found := mysqlError.FindSubmatch(message)
	if found == nil {
		return errors.New("restricted database client failed")
	}
	reason := ImportRefused
	switch string(found[1]) {
	case "1044", "1142", "1227", "1370", "1419", "1449":
		reason = ImportParts
	case "1115", "1273", "1286":
		reason = ImportUnknown
	case "1153", "2006", "2013", "2026", "2055":
		reason = ImportLost
	case "1021", "1114":
		reason = ImportFull
	}
	return fmt.Errorf("%w (error %s, line %s)", reason, found[1], found[2])
}

// lastWords keeps the end of what a program says.
type lastWords struct{ text []byte }

func (l *lastWords) Write(p []byte) (int, error) {
	l.text = append(l.text, p[max(0, len(p)-4096):]...)
	l.text = append(l.text[:0], l.text[max(0, len(l.text)-4096):]...)
	return len(p), nil
}

// An import must not fill the disk of the database server, because every
// website on the server would stop. An empty dir means that the server does not
// say where it stores its data.
type spaceReader struct {
	in   io.Reader
	dir  string
	left int
	err  error
}

const spaceStep = 64 << 20

func (r *spaceReader) Read(p []byte) (int, error) {
	if r.left <= 0 && r.dir != "" {
		if system.CheckSpace(r.dir, spaceStep) != nil {
			r.err = ImportFull
			return 0, r.err
		}
		r.left = spaceStep
	}
	n, err := r.in.Read(p)
	r.left -= n
	return n, err
}

// dumpReader notices a dump that stops too early. The program that writes one
// names itself at the start and says at the end that it is done. When it fails
// in between, the rest is missing and the part before it imports without an
// error. Dumps of other programs have no such name, so nothing is known.
type dumpReader struct {
	in         io.Reader
	head, tail []byte
	done       bool
	end        error
}

var (
	dumpName = regexp.MustCompile(`(?m)^-- (MySQL|MariaDB) dump `)
	dumpDone = []byte("\n-- Dump completed")
)

func (r *dumpReader) Read(p []byte) (int, error) {
	n, err := r.in.Read(p)
	r.head = append(r.head, p[:min(n, 1024-len(r.head))]...)
	// The line can arrive in two pieces.
	r.tail = append(r.tail, p[:n]...)
	r.done = r.done || bytes.Contains(r.tail, dumpDone)
	r.tail = append(r.tail[:0], r.tail[max(0, len(r.tail)-len(dumpDone)):]...)
	r.end = err
	return n, err
}

// cut is only true when everything was read. The database server can refuse a
// statement before that.
func (r *dumpReader) cut() bool {
	return r.end != nil && (r.end != io.EOF || !r.done && dumpName.Match(r.head))
}
