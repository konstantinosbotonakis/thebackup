package database

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

var (
	SwapUnsupported = refuse.New(http.StatusBadRequest, "This database cannot be exchanged safely. Keep the restored copy and check the server requirements.")
	SwapParts       = refuse.New(http.StatusBadRequest, "A replacement can only move ordinary InnoDB and MyISAM tables. This database has other parts, such as views, triggers, foreign keys, other table formats or permissions for single tables. Restore a copy instead.")
	SwapBusy        = refuse.New(http.StatusConflict, "Pause application traffic and close connections to both databases before reviewing the change.")
	SwapConflict    = refuse.New(http.StatusConflict, "Database data, permissions or ownership changed. Check both databases and prepare a fresh review.")
	SwapCopyChanged = refuse.New(http.StatusConflict, "The prepared copy has changed. Check its contents and prepare a new copy from the backup.")
	UndoChanged     = refuse.New(http.StatusConflict, "The databases or their permissions have changed since replacement. Automatic undo is unavailable. Check both databases.")
	SwapUnknown     = errors.New("The database switch could not be verified. Keep writes paused and check both database names before continuing.")
	SwapDenied      = errors.New("The replacement did not happen and nothing changed. Try again at a quieter time.")
	SwapUnreadable  = refuse.New(http.StatusBadRequest, SwapUnsupported.Error()) // The second database.
	SwapTooLarge    = refuse.New(http.StatusBadRequest, "Reading these databases takes too long for a review. The restored copy is complete. Use it under its own name.")
	SwapCopyBusy    = refuse.New(http.StatusBadRequest, "Another program uses the second database. Close it, for example phpMyAdmin, then try again.")
	stagedName      = regexp.MustCompile(`^[a-z0-9]{1,16}_tb[a-f0-9]{12}$`)
)

type Pair struct {
	Engine     plan.DatabaseEngine
	Live, Copy string
}
type dbImage struct {
	Names             []string
	Identity, Content string
	Bytes             int64
	tables            []string // Name and number of every MySQL table that has one. Proves an exchange, excluded from the portable review.
	myisam            bool
}

func (im dbImage) shares(other dbImage) bool {
	return slices.ContainsFunc(im.tables, func(t string) bool { return slices.Contains(other.tables, t) })
}

func (im dbImage) without(other dbImage) dbImage {
	im.tables = slices.DeleteFunc(slices.Clone(im.tables), func(t string) bool { return slices.Contains(other.tables, t) })
	return im
}

type Inspection struct {
	Live, Copy dbImage
	Access     string
	OneByOne   bool `json:"-"`
	Grants     []pgDBGrant
	pgACL      map[uint32]string // Exact precondition for the rename transaction, excluded from the portable review.
}
type SwapReview struct {
	Engine                        plan.DatabaseEngine
	Live, Copy, Revision          string
	CurrentTables, RestoredTables int
	CurrentBytes, RestoredBytes   int64
	OnlyCurrent, OnlyRestored     []string
	Undo                          bool
	OneByOne                      bool `json:",omitempty"` // A crash of the server can leave the move half done.
}

// Approved is what an operator can rely on until the exchange. PostgreSQL needs
// both databases at rest. MySQL and MariaDB serve the website throughout, so
// only the table names of the live side count. The stamp of the prepared copy
// already covers its content, which a review of a large database does not read.
func (p Pair) Approved(info Inspection) Inspection {
	if p.Engine == plan.MySQLEngine {
		info.Live = dbImage{Names: info.Live.Names}
		info.Copy = dbImage{Names: info.Copy.Names, Identity: info.Copy.Identity}
	}
	return info
}

// Stamp identifies the data that must not change before the next exchange.
func (p Pair) Stamp(info Inspection, undo bool) string {
	if undo && p.Engine == plan.PostgresEngine {
		return system.ReviewDigest(info)
	}
	return system.ReviewDigest(info.Copy)
}

// Exchanged tells whether every table moved or none did.
func (p Pair) Exchanged(before, after Inspection) (moved, untouched bool) {
	if p.Engine == plan.PostgresEngine {
		untouched = system.ReviewDigest(after) == system.ReviewDigest(before)
		before.Live, before.Copy = before.Copy, before.Live
		return system.ReviewDigest(after) == system.ReviewDigest(before), untouched
	}
	// One statement moves every table or none. So one restored table on the live
	// side, or one live table on the other, proves the move. The website may have
	// emptied the rest since then. Two MyISAM tables of the same second have the
	// same number and prove nothing.
	live, staged := before.Live.without(before.Copy), before.Copy.without(before.Live)
	same := after.Access == before.Access
	moved = !staged.shares(after.Copy) && (staged.shares(after.Live) || live.shares(after.Copy))
	return same && moved, same && system.ReviewDigest(after.Copy) == system.ReviewDigest(before.Copy)
}

func SwapPair(j job.Job) Pair {
	e := DumpEngine(j.Path)
	return Pair{e, cmp.Or(j.LiveName, e.DumpName(j.Path)), j.Result}
}
func (p Pair) Valid() bool {
	return p.Engine.Module() != "" && p.Engine.ValidName(p.Live) && p.Engine.ValidName(p.Copy) && stagedName.MatchString(p.Copy) && !strings.EqualFold(p.Live, p.Copy)
}

// OwnsPair asks cPanel again. Never rely on the name of a database.
func OwnsPair(ctx context.Context, a account.Account, p Pair) error {
	rows, err := a.Databases(ctx, p.Engine)
	if err != nil {
		return err
	}
	owns := func(name string) bool {
		return slices.ContainsFunc(rows, func(d plan.DatabaseInfo) bool { return d.Name == name })
	}
	if !owns(p.Live) || p.Copy != "" && !owns(p.Copy) {
		return refuse.Denied
	}
	return nil
}

func Difference(a, b []string) []string {
	var names []string
	for _, n := range a {
		if _, ok := slices.BinarySearch(b, n); !ok {
			names = append(names, n)
		}
	}
	return names
}
