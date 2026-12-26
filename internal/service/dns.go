package service

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"thebackup/internal/dns"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) dnsAccess(uid uint32, s job.State) bool {
	return t.permits(uid, "dns", s.DNSRecovery)
}

// authorizeDNS also asks cPanel. The administrator can take the zone editor
// away from a hosting plan.
func (t *Tenant) authorizeDNS(ctx context.Context, uid uint32) error {
	if !t.dnsAccess(uid, t.view()) || uid != 0 && !t.repo.HasFeature(ctx, "zoneedit") {
		return refuse.Denied
	}
	return nil
}

func (t *Tenant) authorizeZone(ctx context.Context, uid uint32, zone string) (dns.OwnedZone, error) {
	var owned dns.OwnedZone
	err := system.Together(
		func() error { return t.authorizeDNS(ctx, uid) },
		func() (err error) { owned, err = dns.Owned(ctx, t.repo.Account, zone); return },
	)
	return owned, err
}

func (t *Tenant) dnsPreview(ctx context.Context, uid uint32, point, zone string) (dns.Review, dns.Zone, error) {
	var empty dns.Review
	s := t.view()
	p, ok := storage.FindPoint(s.Points, point)
	if !plan.ZoneName(zone) || !ok || !p.Supports("dns") {
		return empty, dns.Zone{}, refuse.Denied
	}
	owned, err := t.authorizeZone(ctx, uid, zone)
	if err != nil {
		return empty, dns.Zone{}, err
	}
	var backup, live dns.Zone
	if err := system.Together(
		func() (err error) { backup, err = owned.Saved(ctx, t.repo, point); return },
		func() (err error) { live, err = owned.Live(ctx); return },
	); err != nil {
		return empty, dns.Zone{}, err
	}
	review := dns.CompareZones(zone, live, backup)
	review.Revision = system.ReviewDigest([]any{t.repo.ID, uid, point, zone, live, backup})
	return review, live, nil
}

func (t *Tenant) dnsUndo(s job.State, id string, uid uint32, now time.Time) (job.Job, error) {
	i := s.JobIndex(id)
	if i < 0 || !system.Digest.MatchString(id) || !t.dnsAccess(uid, s) {
		return job.Job{}, refuse.Denied
	}
	j := s.Jobs[i]
	if !t.ownsJob(uid, j) || j.Action != "restoreDNS" || j.State != "Completed" || !now.Before(j.Finished.Add(dns.UndoLifetime)) {
		return job.Job{}, refuse.Missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "dnsundo-"+id)); err != nil {
		return job.Job{}, refuse.Missing
	}
	return j, nil
}

func (t *Tenant) restoreDNS(ctx context.Context, j *job.Job) error {
	var live dns.Zone
	var changes []dns.Change
	var err error
	r := t.repo
	zone := j.Target
	if j.Action == "undoDNS" {
		parent, err := t.dnsUndo(t.view(), j.Parent, j.UID, time.Now())
		if err != nil {
			return err
		}
		file, err := os.Open(filepath.Join(r.Work, "dnsundo-"+j.Parent))
		if err != nil {
			return refuse.Missing
		}
		defer file.Close()
		var h dns.History
		if system.ReadJSON(file, &h) != nil || h.Zone != zone || system.ReviewDigest(h) != parent.DNSUndoHash {
			return refuse.Invalid
		}
		owned, err := t.authorizeZone(ctx, j.UID, zone)
		if err != nil {
			return err
		}
		live, err = owned.Live(ctx)
		if err != nil {
			return err
		}
		if system.ReviewDigest(live) != h.After {
			return dns.Changed
		}
		changes = dns.CompareZones(zone, live, h.Before).Changes
	} else {
		var review dns.Review
		review, live, err = t.dnsPreview(ctx, j.UID, j.Point, zone)
		if err != nil {
			return err
		}
		changes, err = review.Selected(j.DNS, j.Overwrite)
		if err != nil {
			return err
		}
	}
	params, expected, err := dns.ZoneUpdate(zone, live, changes)
	if err != nil {
		return err
	}
	path := filepath.Join(r.Work, "dnsundo-"+j.ID)
	history := dns.History{Zone: zone, Before: live}
	if j.Action == "restoreDNS" {
		if err = system.WriteJSON(path, history); err != nil {
			return err
		}
	}
	owned, err := t.authorizeZone(ctx, j.UID, zone)
	if err != nil {
		return err
	}
	// No automatic retries. Once cPanel starts the write, finish the
	// read-back even if the user closes the panel or cancels the job.
	j.Stage = "applyDNS"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	var reply struct {
		Serial *uint32 `json:"new_serial"`
	}
	writeErr := r.UAPI(finish, "DNS", "mass_edit_zone", params, &reply)
	actual, err := owned.Live(finish)
	if err != nil {
		return dns.Unverified
	}
	if writeErr != nil && system.ReviewDigest(actual) == system.ReviewDigest(live) {
		return writeErr
	}
	if actual.Serial == live.Serial || dns.ZoneContent(actual) != dns.ZoneContent(expected) || writeErr == nil && (reply.Serial == nil || *reply.Serial != actual.Serial) {
		return dns.Unverified
	}
	j.DNSChanges = len(changes)
	if j.Action == "undoDNS" {
		return os.Remove(filepath.Join(r.Work, "dnsundo-"+j.Parent))
	}
	history.After = system.ReviewDigest(actual)
	if err = system.WriteJSON(path, history); err != nil {
		return dns.Unverified
	}
	j.DNSUndoHash = system.ReviewDigest(history)
	return nil
}
