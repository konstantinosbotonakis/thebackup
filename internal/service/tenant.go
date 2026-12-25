package service

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/clone"
	"thebackup/internal/database"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

type Tenant struct {
	orphanID                     string
	resellers                    *resellerStore
	monitors                     *monitorService
	hooks                        *hookStore
	conditions                   *conditionStore
	tickets                      map[string]access.ConditionTicket
	storage                      atomic.Pointer[account.Account]
	managing, switching, retired bool
	groups                       *groupStore
	repo                         storage.Repository
	mu                           sync.Mutex
	state                        job.State
	suspension                   suspension
	cancel                       context.CancelFunc
	browsing                     chan struct{}
	previewWaiting               atomic.Bool
}

var transient = regexp.MustCompile(`^(capture|export|cronwork|s3restore)-[0-9]+$`)

// stopProblems tells what to check after the service stopped in the middle of
// a change outside of TheBackup.
var stopProblems = map[string]string{
	"applyCron":       "Service stopped during cron recovery. Check the current table before taking further action.",
	"applySSL":        "Service stopped during certificate installation. Check the website over HTTPS before starting another restore.",
	"applyRouting":    mail.RouteUnverified.Error(),
	"applyForwarders": "Service stopped during a forwarding change. Review the live forwarders before trying again.",
	"applyMailbox":    "Service stopped during mailbox recovery. Check the address, quota, restrictions and any pending delivery block before trying again.",
	"applyClone":      clone.Unconfirmed.Error(),
	"applyDatabase":   database.SwapUnknown.Error(),
	"applyDBUser":     database.UsersUnconfirmed.Error(),
	"applyDNS":        "The DNS update could not be verified. Check the current zone before making any more changes.",
	"applyFTP":        "Service stopped during FTP recovery. Check the login, directory and quota in cPanel before trying again.",
}

// interrupt ends a job that was running when the service stopped. Nobody
// cancelled it, and nobody knows how far it got.
func interrupt(j *job.Job, now time.Time) {
	j.State, j.Finished, j.DBUser = "Interrupted", now, nil
	j.Problem = "Service stopped during the operation. Check the result before starting again."
	if j.Capture() {
		j.Unconfirmed = true
		j.Problem = "Service stopped during backup. Refresh the catalogue and check secondary copies before starting again."
	} else if text := stopProblems[j.Stage]; text != "" {
		j.Unconfirmed = true
		j.Problem = text
	}
}

func openTenant(r storage.Repository) (*Tenant, error) {
	if r.Held != nil {
		return openHeld(r)
	}
	// Only the daemon owns these random staging paths. Offline recoveries
	// and completed downloads have separate names and lifetimes.
	files, err := os.ReadDir(r.Work)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if transient.MatchString(f.Name()) {
			if err = os.RemoveAll(filepath.Join(r.Work, f.Name())); err != nil {
				return nil, err
			}
		}
	}
	t := &Tenant{repo: r, browsing: make(chan struct{}, 1)}
	data, err := os.ReadFile(filepath.Join(r.Work, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &t.state); err != nil {
		return nil, err
	}
	interrupted := false
	for i := range t.state.Jobs {
		j := &t.state.Jobs[i]
		for k := range j.Hooks {
			h := &j.Hooks[k]
			if h.Status == "Running" || h.Status == "Waiting" {
				h.Status = "Interrupted"
				interrupted = true
			}
		}
		if j.State != "Running" {
			// An earlier cleanup failed. The login still exists.
			if j.Action == "restoreDatabase" && j.CleanupUser != "" && !j.Active() {
				if err := database.Revoke(context.Background(), r.Account, j, ""); err != nil {
					log.Printf("job %s still needs database login cleanup: %v", j.ID, err)
				} else {
					interrupted = true
				}
			}
			continue
		}
		interrupted = true
		interrupt(j, time.Now())
		if j.Action == "restoreDatabase" && j.CleanupUser != "" {
			if err := database.Revoke(context.Background(), r.Account, j, ""); err != nil {
				log.Printf("interrupted job %s needs database login cleanup", j.ID)
			}
		}
	}
	if interrupted {
		// On a full disk the next start comes to the same result.
		if err := t.save(t.state); err != nil {
			log.Printf("cannot record the interrupted jobs in %s: %v", r.Work, err)
		}
	}
	return t, nil
}

func (t *Tenant) save(s job.State) error {
	if t.retired {
		return account.OnHold
	}
	if t.repo.Held != nil {
		if err := system.WriteJSON(recoveryJournal(t.repo), s.Jobs); err != nil {
			return err
		}
		t.state = s
		return nil
	}
	if err := system.WriteJSON(filepath.Join(t.repo.Work, "state.json"), s); err != nil {
		return err
	}
	t.state = s
	if t.monitors != nil {
		t.monitors.signal()
	}
	return nil
}

func (t *Tenant) view() job.State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state
}
