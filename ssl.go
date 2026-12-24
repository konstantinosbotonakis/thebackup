package main

import (
	"context"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const sslUndoLifetime = 24 * time.Hour

var sslRejected = errors.New("cPanel did not install the requested certificate")

type sslSelection struct {
	Revision, Fingerprint string
	Confirm               bool
}

type sslReview struct {
	Target, Revision      string
	Names                 []string
	Current               *sslCertificate
	AutoSSL, UndoPossible bool
	Options               []sslOption
}

type sslHistory struct {
	Target, After string
	PublicChain   []byte
}

type sslPlan struct {
	review   sslReview
	site     sslSite
	previous []byte
	material map[string]sslMaterial
}

func (t *Tenant) sslPoint(ctx context.Context, uid uint32, id string) error {
	p, ok := findPoint(t.view().Points, id)
	if !ok || !p.supports("ssl") {
		return denied
	}
	return t.authorizeSSL(ctx, uid)
}

func (t *Tenant) planSSL(ctx context.Context, uid uint32, point, target string, store *sslArchive) (sslPlan, error) {
	var p sslPlan
	if err := t.sslPoint(ctx, uid, point); err != nil {
		return p, err
	}
	if !zoneName(target) {
		return p, invalid
	}
	site, err := t.repo.currentSSL(ctx, target)
	if err != nil {
		return p, err
	}
	if err = t.repo.readSSL(ctx, point, store); err != nil {
		return p, err
	}
	p.site = site
	v := sslReview{Target: site.Target, Current: site.Current, Names: site.required, AutoSSL: site.AutoSSL}
	v.Options, p.material = store.options(site, time.Now())
	if chain, e := site.handshake(ctx); e == nil && site.ownsNames(chain[0]) && sslCoverage(chain[0], site.required) && supportedSSLKey(chain[0].PublicKey) {
		// cPanel can reuse its original key by matching the certificate.
		// Retain the verified public chain only, never fetch a live private key.
		p.previous = sslPublicPEM(chain)
		v.UndoPossible = true
	}
	v.Revision = reviewDigest([]any{t.repo.ID, uid, point, site.revision(), v})
	p.review = v
	return p, nil
}

func (p sslPlan) selectSSL(choice *sslSelection) (sslMaterial, error) {
	if choice == nil || !choice.Confirm {
		return sslMaterial{}, denied
	}
	if p.review.Revision != choice.Revision {
		return sslMaterial{}, sslChanged
	}
	m, ok := p.material[choice.Fingerprint]
	if !ok || len(m.key) == 0 {
		return sslMaterial{}, sslBlocked
	}
	return m, nil
}

func (t *Tenant) sslUndo(s State, id string, uid uint32, now time.Time) (Job, error) {
	i := s.jobIndex(id)
	if i < 0 || !digest.MatchString(id) || !t.sslAccess(uid, s) {
		return Job{}, denied
	}
	j := s.Jobs[i]
	if !t.ownsJob(uid, j) || j.Action != "restoreSSL" || j.State != "Completed" || !digest.MatchString(j.SSLUndoHash) || !now.Before(j.Finished.Add(sslUndoLifetime)) {
		return Job{}, missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "sslundo-"+id)); err != nil {
		return Job{}, missing
	}
	return j, nil
}

func (t *Tenant) previousSSL(ctx context.Context, j Job) (sslSite, sslMaterial, error) {
	var empty sslSite
	var material sslMaterial
	parent, err := t.sslUndo(t.view(), j.Parent, j.UID, time.Now())
	if err != nil {
		return empty, material, err
	}
	if err = t.authorizeSSL(ctx, j.UID); err != nil {
		return empty, material, err
	}
	file, err := os.Open(filepath.Join(t.repo.Work, "sslundo-"+j.Parent))
	if err != nil {
		return empty, material, missing
	}
	defer file.Close()
	var h sslHistory
	if readJSON(file, &h) != nil || h.Target != j.Target || reviewDigest(h) != parent.SSLUndoHash {
		return empty, material, invalid
	}
	site, err := t.repo.currentSSL(ctx, j.Target)
	if err != nil {
		return empty, material, err
	}
	if h.After != site.revision() {
		return empty, material, sslChanged
	}
	if _, err = site.handshake(ctx); err != nil {
		return empty, material, sslChanged
	}
	store := newSSLArchive()
	defer store.clear()
	if err = store.addPEM(h.PublicChain); err != nil || len(store.leaves) != 1 || len(store.keys) > 0 {
		return empty, material, invalid
	}
	for _, cert := range store.leaves {
		m, issue := store.validate(cert, site, time.Now(), false)
		if issue != "" {
			return empty, material, sslBlocked
		}
		material = m
	}
	return site, material, nil
}

func (a Account) installSSL(ctx context.Context, site sslSite, m sslMaterial) (bool, error) {
	// whmapi1 accepts decoded parameter values over JSON stdin. Never put
	// credentials in URLs, process arguments, history, stderr or API results.
	params := map[string]any{"domain": site.Target, "vhost_names": []string{site.Target}, "cert": string(sslPublicPEM([]*x509.Certificate{m.leaf}))}
	if len(m.key) > 0 {
		params["key"] = string(m.key)
	}
	if len(m.chain) > 0 {
		params["cabundle"] = string(sslPublicPEM(m.chain))
	}
	defer clear(params)
	var answer struct {
		Domain, User string
		Warning      []string `json:"warning_domains"`
		Working      []string `json:"working_domains"`
	}
	if err := a.uapiInput(ctx, "SSL", "install_ssl", params, &answer); err != nil {
		return false, err
	}
	if answer.User != "" && answer.User != a.Name || answer.Domain != "" && !strings.EqualFold(answer.Domain, site.Target) {
		return false, nil
	}
	for _, name := range site.required {
		if slices.Contains(answer.Warning, name) || len(answer.Working) > 0 && !slices.Contains(answer.Working, name) {
			return false, nil
		}
	}
	return true, nil
}

func (t *Tenant) restoreSSL(ctx context.Context, j *Job) error {
	var old sslSite
	var material sslMaterial
	var previous []byte
	var err error
	if j.Action == "undoSSL" {
		old, material, err = t.previousSSL(ctx, *j)
		if err != nil {
			return err
		}
	} else {
		store := newSSLArchive()
		defer store.clear()
		plan, e := t.planSSL(ctx, j.UID, j.Point, j.Target, store)
		if e != nil {
			return e
		}
		material, err = plan.selectSSL(j.SSL)
		if err != nil {
			return err
		}
		old, previous = plan.site, plan.previous
	}
	if err = t.authorizeSSL(ctx, j.UID); err != nil {
		return err
	}
	current, err := t.repo.currentSSL(ctx, j.Target)
	if err != nil {
		return err
	}
	if old.revision() != current.revision() || !current.ownsNames(material.leaf) {
		return sslChanged
	}
	if time.Now().After(material.leaf.NotAfter) {
		return sslBlocked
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
	accepted, writeErr := t.repo.installSSL(finish, current, material)
	after, err := t.repo.currentSSL(finish, j.Target)
	if err != nil {
		return sslUnverified
	}
	if writeErr != nil && after.revision() == old.revision() {
		return sslRejected
	}
	if writeErr == nil && !accepted || after.Current == nil || after.Current.Fingerprint != sslID(material.leaf.Raw) ||
		!slices.Equal(after.Names, old.Names) || !sslCoverage(material.leaf, after.required) {
		return sslUnverified
	}
	// Apache may reload asynchronously after the API returns.
	probe, stop := context.WithTimeout(finish, 25*time.Second)
	defer stop()
	for {
		if _, err = after.handshake(probe); err == nil {
			break
		}
		if errors.Is(err, sslUnavailable) {
			return sslUnverified
		}
		select {
		case <-probe.Done():
			return sslUnverified
		case <-time.After(time.Second):
		}
	}
	if j.Action == "undoSSL" {
		if err = os.Remove(filepath.Join(t.repo.Work, "sslundo-"+j.Parent)); err != nil {
			return sslUnverified
		}
	} else if len(previous) > 0 {
		h := sslHistory{j.Target, after.revision(), previous}
		if err = writeJSON(filepath.Join(t.repo.Work, "sslundo-"+j.ID), h); err != nil {
			return sslUnverified
		}
		j.SSLUndoHash = reviewDigest(h)
	}
	return nil
}
