package database

import (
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
)

// Problems are the reasons that a person can do something about.
var Problems = []error{ImportFull, ImportParts, ImportUnknown, ImportLost, ImportRefused, PostgresExtension, SwapParts, SwapTooLarge, SwapUnreadable}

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
