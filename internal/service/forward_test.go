package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestForwardersEncryptedUndoAndPermissions(t *testing.T) {
	dir := t.TempDir()
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 1001, GID: 1001}, ID: system.Token()}, Key: filepath.Join(dir, "key"), Work: dir}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	id := system.Token()
	h := mail.ForwardHistory{After: system.Token(), Rules: []mail.ForwardRule{{From: "owner@shop.test", To: "private@other.test"}}}
	testkit.Must(t, mail.SaveForwardUndo(r, id, h))
	recovered, err := mail.LoadForwardUndo(r, id)
	testkit.Must(t, err)
	if recovered.After != h.After || !slices.Equal(recovered.Rules, h.Rules) {
		t.Fatal(recovered)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "forwardundo-"+id))
	testkit.Must(t, err)
	var data []byte
	testkit.Must(t, json.Unmarshal(raw, &data))
	if bytes.Contains(data, []byte("private@other.test")) {
		t.Fatal("plaintext undo")
	}
	r2 := r
	r2.ID = system.Token()
	if _, err = mail.LoadForwardUndo(r2, id); err != refuse.Invalid {
		t.Fatal("other account")
	}
	other := system.Token()
	testkit.Must(t, system.WriteJSON(filepath.Join(dir, "forwardundo-"+other), data))
	if _, err = mail.LoadForwardUndo(r, other); err != refuse.Invalid {
		t.Fatal("job substitution")
	}
	data[0] ^= 1
	testkit.Must(t, system.WriteJSON(filepath.Join(dir, "forwardundo-"+other), data))
	if _, err = mail.LoadForwardUndo(r, other); err != refuse.Invalid {
		t.Fatal("tampered undo")
	}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	now := time.Now()
	j := job.Job{ID: id, Action: "restoreForwarders", State: "Completed", UID: 1001, ForwardKinds: job.ForwardGrants{Address: true}, Finished: now}
	s := job.State{Jobs: []job.Job{j}, MailRecovery: true, Points: []storage.Point{{Partial: true, Parts: []string{"forwarders"}, ForwardIndex: true}}}
	if _, err = tenant.forwardUndo(s, id, 1001, now); err != refuse.Denied || len(tenant.visiblePoints(1001, s)) != 0 {
		t.Fatal("mailbox grant leaked forwarders")
	}
	s.ForwardRecovery = true
	if _, err = tenant.forwardUndo(s, id, 1001, now); err != nil || len(tenant.visiblePoints(1001, s)) != 1 || len(tenant.visiblePoints(1002, s)) != 0 {
		t.Fatal("visibility")
	}
	if _, err = tenant.forwardUndo(s, id, 0, now); err != refuse.Denied {
		t.Fatal("other operator")
	}
	if _, err = tenant.forwardUndo(s, id, 1001, now.Add(24*time.Hour)); err != refuse.Missing {
		t.Fatal("expiry")
	}
	if !committing((job.Job{Stage: "applyForwarders"})) {
		t.Fatal("cancellable after write started")
	}
	outcome(&j, now, nil, mail.ForwardUnverified)
	if !j.Unconfirmed || j.State != "Partial" || j.Retryable(mail.ForwardUnverified) {
		t.Fatal("uncertain mutation")
	}
	outcome(&j, now, nil, mail.ForwardChanged)
	if j.State != "Conflict" {
		t.Fatal("stale plan")
	}
	s.DomainForwardRecovery = true
	policy := job.Portable(s)
	testkit.Must(t, policy.Validate(r.Account))
	if !errors.Is(policy.Validate(account.Account{Directory: "/srv/lab"}), refuse.Invalid) {
		t.Fatal("directory grant")
	}
	resume := recovery.Resume(policy, now, nil, system.Token())
	if !resume.ForwardRecovery || !resume.DomainForwardRecovery || len(resume.Jobs) != 0 {
		t.Fatal("invalid import")
	}
}

func TestForwardersInterruptedChangesNeverReplay(t *testing.T) {
	for _, action := range []string{"restoreForwarders", "undoForwarders"} {
		t.Run(action, func(t *testing.T) {
			r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 1001, GID: 1001}, ID: system.Token()}, Work: t.TempDir()}
			j := job.Job{ID: system.Token(), UID: 1001, Action: action, Stage: "applyForwarders", State: "Running", Attempt: 1, RetryLimit: 3, DelaySeconds: 60,
				Forward: &job.ForwardSelection{Revision: system.Token(), Selected: []int{1}, Confirm: true}}
			tnt, err := openTenant(r)
			testkit.Must(t, err)
			testkit.Must(t, tnt.save(job.State{Jobs: []job.Job{j}, ForwardRecovery: true}))
			tnt.cancel = func() { t.Fatal("write interrupted by cancel") }
			if err = tnt.request(Request{ID: j.ID, Action: "cancel"}, 1001, "Account", time.Now()); err != refuse.Busy {
				t.Fatal("cancel reached committed change", err)
			}
			for range 2 {
				tnt, err = openTenant(r)
				testkit.Must(t, err)
				state := tnt.view()
				got := state.Jobs[0]
				if !got.Unconfirmed || got.State != "Interrupted" || got.Problem == "" || ready(got, time.Now()) || active(state) {
					t.Fatal("unsafe interrupted state")
				}
				if err = tnt.request(Request{ID: j.ID, Action: "retryNow"}, 0, "Administrator", time.Now()); err != refuse.Missing {
					t.Fatal("replayed interrupted change")
				}
				if _, err = tnt.forwardUndo(state, j.ID, j.UID, time.Now()); err == nil {
					t.Fatal("allowed blind undo")
				}
			}
		})
	}
}

func TestChangesStopBeforeTheTimeLimit(t *testing.T) {
	start := time.Now()
	p := pace{deadline: start.Add(5 * time.Minute)}
	done := 0
	// 32 changes of 20 seconds each do not fit in five minutes.
	for now := start; done < 32 && p.next(true, now) == nil; now = now.Add(20 * time.Second) {
		done++
	}
	if done != 13 {
		t.Fatal("changes started", done)
	}
	p = pace{deadline: start.Add(5 * time.Minute)}
	if p.next(true, start) != nil || p.next(true, start.Add(time.Minute)) != nil || p.next(true, start.Add(3*time.Minute)) != mail.StopTime {
		t.Fatal("the slowest change decides")
	}
	if (&pace{deadline: start.Add(time.Hour)}).next(false, start) != mail.StopDenied {
		t.Fatal("no permission")
	}
}

// The person reads why it stopped, and the finished changes are not in doubt.
func TestStoppedChangesSayWhy(t *testing.T) {
	seen := map[string]bool{}
	for _, reason := range []error{mail.StopRefused, mail.StopDenied, mail.StopTime, mail.StopChanged} {
		j := job.Job{Action: "restoreForwarders"}
		outcome(&j, time.Now(), nil, reason)
		if j.State != "Partial" || j.Unconfirmed || j.Problem != reason.Error() || seen[j.Problem] {
			t.Fatal(j)
		}
		seen[j.Problem] = true
	}
}
