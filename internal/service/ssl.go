package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/ssl"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) sslPoint(ctx context.Context, uid uint32, id string) error {
	p, ok := storage.FindPoint(t.view().Points, id)
	if !ok || !p.Supports("ssl") {
		return refuse.Denied
	}
	return t.authorizeSSL(ctx, uid)
}

func (t *Tenant) planSSL(ctx context.Context, uid uint32, point, target string, store *ssl.Archive) (ssl.Plan, error) {
	var p ssl.Plan
	if err := t.sslPoint(ctx, uid, point); err != nil {
		return p, err
	}
	if !plan.ZoneName(target) {
		return p, refuse.Invalid
	}
	var site ssl.Site
	if err := system.Together(
		func() (err error) { site, err = ssl.CurrentSSL(ctx, t.repo.Account, target); return },
		func() error { return ssl.ReadSSL(ctx, t.repo, point, store) },
	); err != nil {
		return p, err
	}
	p.Site = site
	v := ssl.Review{Target: site.Target, Current: site.Current, Names: site.Required, AutoSSL: site.AutoSSL}
	v.Options, p.Material = store.Options(ctx, site, time.Now())
	if err := ctx.Err(); err != nil {
		return p, err
	}
	if chain, e := site.Handshake(ctx); e == nil && site.CanReturnTo(chain) {
		// cPanel can reuse its original key by matching the certificate.
		// Retain the verified public chain only, never fetch a live private key.
		p.Previous = ssl.PublicPEM(chain)
		v.UndoPossible = true
	}
	v.Revision = system.ReviewDigest([]any{t.repo.ID, uid, point, site.Revision(), v})
	p.Review = v
	return p, nil
}

func (t *Tenant) sslUndo(s job.State, id string, uid uint32, now time.Time) (job.Job, error) {
	i := s.JobIndex(id)
	if i < 0 || !system.Digest.MatchString(id) || !t.sslAccess(uid, s) {
		return job.Job{}, refuse.Denied
	}
	j := s.Jobs[i]
	if !t.ownsJob(uid, j) || j.Action != "restoreSSL" || j.State != "Completed" || !system.Digest.MatchString(j.SSLUndoHash) || !now.Before(j.Finished.Add(ssl.UndoLifetime)) {
		return job.Job{}, refuse.Missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "sslundo-"+id)); err != nil {
		return job.Job{}, refuse.Missing
	}
	return j, nil
}

func (t *Tenant) previousSSL(ctx context.Context, j job.Job) (ssl.Site, ssl.Material, error) {
	var empty ssl.Site
	var material ssl.Material
	parent, err := t.sslUndo(t.view(), j.Parent, j.UID, time.Now())
	if err != nil {
		return empty, material, err
	}
	if err = t.authorizeSSL(ctx, j.UID); err != nil {
		return empty, material, err
	}
	file, err := os.Open(filepath.Join(t.repo.Work, "sslundo-"+j.Parent))
	if err != nil {
		return empty, material, refuse.Missing
	}
	defer file.Close()
	var h ssl.History
	if system.ReadJSON(file, &h) != nil || h.Target != j.Target || system.ReviewDigest(h) != parent.SSLUndoHash {
		return empty, material, refuse.Invalid
	}
	site, err := ssl.CurrentSSL(ctx, t.repo.Account, j.Target)
	if err != nil {
		return empty, material, err
	}
	if h.After != site.Revision() {
		return empty, material, ssl.Changed
	}
	if _, err = site.Handshake(ctx); err != nil {
		return empty, material, ssl.Changed
	}
	store := ssl.NewSSLArchive()
	defer store.Clear()
	if err = store.AddPEM(h.PublicChain); err != nil || len(store.Leaves) != 1 || len(store.Keys) > 0 {
		return empty, material, refuse.Invalid
	}
	// The certificate of today can cover more names than the one before it. An
	// undo needs only those of the website itself.
	wanted := site
	wanted.Required = site.Names
	for _, cert := range store.Leaves {
		m, issue := store.Validate(cert, wanted, time.Now(), false)
		if issue != "" {
			return empty, material, ssl.Blocked
		}
		material = m
	}
	return site, material, nil
}

func (t *Tenant) restoreSSL(ctx context.Context, j *job.Job) error {
	var old ssl.Site
	var material ssl.Material
	var previous []byte
	var err error
	if j.Action == "undoSSL" {
		old, material, err = t.previousSSL(ctx, *j)
		if err != nil {
			return err
		}
	} else {
		store := ssl.NewSSLArchive()
		defer store.Clear()
		plan, e := t.planSSL(ctx, j.UID, j.Point, j.Target, store)
		if e != nil {
			return e
		}
		material, err = plan.SelectSSL(j.SSL)
		if err != nil {
			return err
		}
		old, previous = plan.Site, plan.Previous
	}
	if err = t.authorizeSSL(ctx, j.UID); err != nil {
		return err
	}
	current, err := ssl.CurrentSSL(ctx, t.repo.Account, j.Target)
	if err != nil {
		return err
	}
	if old.Revision() != current.Revision() || !current.OwnsNames(material.Leaf) {
		return ssl.Changed
	}
	if j.Action == "undoSSL" {
		current.Required = current.Names
	}
	if time.Now().After(material.Leaf.NotAfter) {
		return ssl.Blocked
	}
	j.Stage = "applySSL"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Once installation starts, resolve the outcome even if the request
	// disappears. Never replay a write after losing its acknowledgement.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	accepted, writeErr := ssl.InstallSSL(finish, t.repo.Account, current, material)
	after, err := ssl.CurrentSSL(finish, t.repo.Account, j.Target)
	if err != nil {
		return ssl.Unverified
	}
	if writeErr != nil && after.Revision() == old.Revision() {
		return errors.Join(ssl.Rejected, writeErr)
	}
	if writeErr == nil && !accepted || after.Current == nil || after.Current.Fingerprint != ssl.ID(material.Leaf.Raw) ||
		!slices.Equal(after.Names, old.Names) || !ssl.Coverage(material.Leaf, after.Required) {
		return ssl.Unverified
	}
	// Apache may reload asynchronously after the API returns.
	probe, stop := context.WithTimeout(finish, 25*time.Second)
	defer stop()
	for {
		if _, err = after.Handshake(probe); err == nil {
			break
		}
		if errors.Is(err, ssl.Unavailable) {
			return ssl.Unverified
		}
		select {
		case <-probe.Done():
			return ssl.Unverified
		case <-time.After(time.Second):
		}
	}
	if j.Action == "undoSSL" {
		if err = os.Remove(filepath.Join(t.repo.Work, "sslundo-"+j.Parent)); err != nil {
			return ssl.Unverified
		}
	} else if len(previous) > 0 {
		h := ssl.History{Target: j.Target, After: after.Revision(), PublicChain: previous}
		if err = system.WriteJSON(filepath.Join(t.repo.Work, "sslundo-"+j.ID), h); err != nil {
			return ssl.Unverified
		}
		j.SSLUndoHash = system.ReviewDigest(h)
	}
	return nil
}
