package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	dbSwapUnsupported = refuse(http.StatusBadRequest, "This database cannot be exchanged safely. Keep the restored copy and check the server requirements.")
	dbSwapBusy        = refuse(http.StatusConflict, "Pause application traffic and close connections to both databases before reviewing the change.")
	dbSwapConflict    = refuse(http.StatusConflict, "Database data, permissions or ownership changed. Check both databases and prepare a fresh review.")
	dbSwapCopyChanged = refuse(http.StatusConflict, "The prepared copy has changed. Check its contents and prepare a new copy from the backup.")
	dbUndoChanged     = refuse(http.StatusConflict, "The databases or their permissions have changed since replacement. Automatic undo is unavailable. Check both databases.")
	dbSwapUnknown     = errors.New("The database switch could not be verified. Keep writes paused and check both database names before continuing.")
	dbSwapDenied      = errors.New("The replacement did not happen and nothing changed. Try again at a quieter time.")
	dbSwapCopyBusy    = refuse(http.StatusBadRequest, "Another program uses the second database. Close it, for example phpMyAdmin, then try again.")
	stagedName        = regexp.MustCompile(`^[a-z0-9]{1,16}_tb[a-f0-9]{12}$`)
)

type dbPair struct {
	Engine     databaseEngine
	Live, Copy string
}
type dbImage struct {
	Names             []string
	Identity, Content string
	Bytes             int64
	tables            []string // Name and number of every MySQL table that has one. Proves an exchange, excluded from the portable review.
}

func (im dbImage) shares(other dbImage) bool {
	return slices.ContainsFunc(im.tables, func(t string) bool { return slices.Contains(other.tables, t) })
}

type dbInspection struct {
	Live, Copy dbImage
	Access     string
	Grants     []pgDBGrant
	pgACL      map[uint32]string // Exact precondition for the rename transaction, excluded from the portable review.
}
type swapReview struct {
	Engine                        databaseEngine
	Live, Copy, Revision          string
	CurrentTables, RestoredTables int
	CurrentBytes, RestoredBytes   int64
	OnlyCurrent, OnlyRestored     []string
	Undo                          bool
}

// approved is what an operator can rely on until the exchange. PostgreSQL needs
// both databases at rest. MySQL and MariaDB serve the website throughout, so
// only the table names of the live side count.
func (p dbPair) approved(info dbInspection) dbInspection {
	if p.Engine == mysqlEngine {
		info.Live = dbImage{Names: info.Live.Names}
	}
	return info
}

// stamp identifies the data that must not change before the next exchange.
func (p dbPair) stamp(info dbInspection, undo bool) string {
	if undo && p.Engine == postgresEngine {
		return reviewDigest(info)
	}
	return reviewDigest(info.Copy)
}

// exchanged tells whether every table moved or none did.
func (p dbPair) exchanged(before, after dbInspection) (moved, untouched bool) {
	if p.Engine == postgresEngine {
		untouched = reviewDigest(after) == reviewDigest(before)
		before.Live, before.Copy = before.Copy, before.Live
		return reviewDigest(after) == reviewDigest(before), untouched
	}
	// One statement moves every table or none, and a number is never used twice.
	// So one restored table on the live side, or one live table on the other,
	// proves the move. The website may have emptied the rest since then.
	same := after.Access == before.Access
	moved = !before.Copy.shares(after.Copy) && (before.Copy.shares(after.Live) || before.Live.shares(after.Copy))
	return same && moved, same && reviewDigest(after.Copy) == reviewDigest(before.Copy)
}

func (j Job) swapPair() dbPair {
	e := dumpEngine(j.Path)
	return dbPair{e, e.dumpName(j.Path), j.Result}
}
func (p dbPair) valid() bool {
	return p.Engine.module() != "" && p.Engine.validName(p.Live) && p.Engine.validName(p.Copy) && stagedName.MatchString(p.Copy) && !strings.EqualFold(p.Live, p.Copy)
}
func (t *Tenant) swapAccess(uid uint32, s State, e databaseEngine) bool {
	return t.databasePermission(uid, s, e, false) && t.permits(uid, string(e)+"Replace", e == mysqlEngine && s.MySQLReplace || e == postgresEngine && s.PostgresReplace)
}
func (t *Tenant) swapAllowed(ctx context.Context, uid uint32, p dbPair) error {
	if !t.swapAccess(uid, t.view(), p.Engine) || t.storageRepo().role(uid) == "" || uid != 0 && t.repo.uapi(ctx, "Features", "has_feature", map[string]string{"name": string(p.Engine)}, nil) != nil {
		return denied
	}
	if p.Engine == mysqlEngine {
		var host struct {
			Remote *int `json:"is_remote"`
		}
		if t.repo.mysqlAPI(ctx, "get_server_information", nil, &host) != nil || host.Remote == nil || *host.Remote != 0 {
			return dbSwapUnsupported
		}
	}
	return t.repo.ownsPair(ctx, p)
}

// ownsPair asks cPanel again. Never rely on the name of a database.
func (a Account) ownsPair(ctx context.Context, p dbPair) error {
	rows, err := a.databases(ctx, p.Engine)
	if err != nil {
		return err
	}
	owns := func(name string) bool {
		return slices.ContainsFunc(rows, func(d databaseInfo) bool { return d.Name == name })
	}
	if !owns(p.Live) || p.Copy != "" && !owns(p.Copy) {
		return denied
	}
	return nil
}

// The only possible target is the original name embedded in the verified
// dump path. The other name is generated by the completed import job.
func (t *Tenant) swapSource(s State, id string, uid uint32, undo bool, now time.Time) (Job, error) {
	i := s.jobIndex(id)
	if i < 0 || !digest.MatchString(id) {
		return Job{}, missing
	}
	j := s.Jobs[i]
	p := j.swapPair()
	if !p.valid() || !t.ownsJob(uid, j) || !t.swapAccess(uid, s, p.Engine) {
		return Job{}, denied
	}
	if j.State != "Completed" || j.Unconfirmed || j.Tables < 1 || j.CleanupUser != "" || !digest.MatchString(j.DBStamp) || !now.Before(j.Finished.Add(dbUndoLifetime)) {
		return Job{}, missing
	}
	if undo {
		if j.Action != "restoreDatabaseInPlace" || j.Target != p.Live {
			return Job{}, missing
		}
	} else if j.Action != "restoreDatabase" || !j.PrepareSwap {
		return Job{}, missing
	}
	for _, child := range s.Jobs {
		if child.Parent == id && child.Stage == "applyDatabase" && (child.State == "Completed" || child.Unconfirmed || child.State == "Interrupted") {
			return Job{}, missing
		}
	}
	return j, nil
}

func (t *Tenant) inspectPair(ctx context.Context, uid uint32, p dbPair, measure bool) (dbInspection, error) {
	var info dbInspection
	if !p.valid() {
		return info, denied
	}
	if err := t.swapAllowed(ctx, uid, p); err != nil {
		return info, err
	}
	var err error
	if p.Engine == mysqlEngine {
		info, err = inspectMySQL(ctx, t.repo.Account, p, measure)
	} else {
		info, err = inspectPG(ctx, t.repo.Account, p)
	}
	if err != nil {
		return dbInspection{}, err
	}
	if err = t.swapAllowed(ctx, uid, p); err != nil {
		return dbInspection{}, err
	}
	return info, nil
}

func (t *Tenant) restoreSQLCopy(ctx context.Context, j *Job, f *os.File) error {
	p := j.swapPair()
	if j.PrepareSwap {
		if err := t.swapAllowed(ctx, j.UID, p); err != nil {
			return err
		}
	}
	var err error
	if p.Engine == mysqlEngine {
		err = t.recoverDatabase(ctx, j, f)
	} else {
		err = t.recoverPostgres(ctx, j, f)
	}
	if err != nil || !j.PrepareSwap {
		return err
	}
	info, err := t.inspectPair(ctx, j.UID, j.swapPair(), false)
	if err != nil {
		return err
	}
	if len(info.Copy.Names) != j.Tables {
		return dbSwapConflict
	}
	j.DBStamp = p.stamp(info, false)
	return nil
}

func difference(a, b []string) []string {
	var names []string
	for _, n := range a {
		if _, ok := slices.BinarySearch(b, n); !ok {
			names = append(names, n)
		}
	}
	return names
}

func (t *Tenant) reviewSwitch(ctx context.Context, uid uint32, id string, undo, measure bool) (swapReview, dbInspection, error) {
	var v swapReview
	before, err := t.swapSource(t.view(), id, uid, undo, time.Now())
	if err != nil {
		return v, dbInspection{}, err
	}
	p := before.swapPair()
	info, err := t.inspectPair(ctx, uid, p, measure)
	if err != nil {
		return v, dbInspection{}, err
	}
	if p.stamp(info, undo) != before.DBStamp {
		if undo {
			return v, dbInspection{}, dbUndoChanged
		}
		return v, dbInspection{}, dbSwapCopyChanged
	}
	// A long export can outlive a reseller grant, the review window or a
	// concurrent exchange. Do not return an obsolete review in that case.
	if _, err = t.swapSource(t.view(), id, uid, undo, time.Now()); err != nil {
		return v, dbInspection{}, err
	}
	v = swapReview{Engine: p.Engine, Live: p.Live, Copy: p.Copy, Undo: undo,
		CurrentTables: len(info.Live.Names), RestoredTables: len(info.Copy.Names),
		CurrentBytes: info.Live.Bytes, RestoredBytes: info.Copy.Bytes,
		OnlyCurrent: difference(info.Live.Names, info.Copy.Names), OnlyRestored: difference(info.Copy.Names, info.Live.Names)}
	v.Revision = reviewDigest([]any{t.repo.ID, t.repo.Identity, id, uid, before.Grant, p, undo, p.approved(info)})
	return v, info, nil
}

func (t *Tenant) switchDatabase(ctx context.Context, j *Job) error {
	p := j.swapPair()
	v, before, err := t.reviewSwitch(ctx, j.UID, j.Parent, j.Action == "undoDatabase", false)
	if err != nil {
		return err
	}
	if v.Revision != j.DBStamp || p.Live != v.Live || p.Copy != v.Copy || p.Engine != j.DBEngine || j.Target != v.Live {
		return dbSwapConflict
	}
	if !t.liveGrant(*j) || ctx.Err() != nil {
		return denied
	}
	if err = t.checkConditions(*j); err != nil {
		return err
	}
	j.Stage = "applyDatabase"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	// A cancellation accepted just before checkpoint must still win.
	if err = ctx.Err(); err != nil {
		return err
	}
	// Never interrupt an exchange halfway through. A lost acknowledgement
	// is resolved by comparing both databases before offering any undo.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	if p.Engine == mysqlEngine {
		before, err = switchMySQL(finish, t.repo.Account, p, before)
	} else {
		err = switchPG(finish, t.repo.Account, p, before)
	}
	after, check := t.inspectPair(finish, j.UID, p, false)
	for try := 0; check != nil && try < 3 && pause(finish); try++ {
		after, check = t.inspectPair(finish, j.UID, p, false)
	}
	if check != nil {
		return dbSwapUnknown
	}
	moved, untouched := p.exchanged(before, after)
	if err != nil && untouched {
		return dbSwapDenied
	}
	if !moved {
		return dbSwapUnknown
	}
	j.DBStamp = p.stamp(after, true)
	j.Tables = len(after.Live.Names)
	return nil
}
