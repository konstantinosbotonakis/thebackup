package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"thebackup/internal/monitor"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

const vaultIncomplete = "The vault cannot be saved while the files of these accounts cannot be read: {}"

func (s *Service) vaultAction(q Request, uid uint32) (Result, error) {
	var result Result
	if uid != 0 {
		return result, refuse.Denied
	}
	var notify bool
	defer func() {
		if notify {
			select {
			case s.vaultWake <- struct{}{}:
			default:
			}
		}
	}()
	if q.Action != "vaultStatus" {
		lock, err := system.Acquire("vault.lock")
		if err != nil {
			return result, err
		}
		defer lock.Close()
	}
	cfg, err := recovery.ReadVaultSchedule()
	if err != nil {
		return result, err
	}
	result.Vault = &cfg.VaultStatus
	defer func() { cfg.Problem = s.vaultProblem() }()
	if q.Action == "vaultStatus" {
		if s.vaultStuck.Load() {
			cfg.Status = "Failed"
		}
		return result, nil
	}
	if !cfg.Configured {
		return result, refuse.Missing
	}
	if cfg.Status == "Queued" || cfg.Status == "Running" {
		return result, refuse.Busy
	}
	switch q.Action {
	case "vaultSchedule":
		if !recovery.ValidVaultTime(q.Schedule) {
			return result, refuse.Invalid
		}
		cfg.Schedule = q.Schedule
	case "vaultBackup":
		cfg.Status = "Queued"
	default:
		return result, refuse.Invalid
	}
	if err = system.WriteJSON(recovery.SchedulePath, cfg); err != nil {
		return result, err
	}
	notify = true
	return result, nil
}

// vaultProblem explains why no vault backup can succeed. A copy without one of
// the accounts would look complete and lose its key.
func (s *Service) vaultProblem() string {
	if len(s.damaged) == 0 {
		return ""
	}
	names := strings.Join(slices.Sorted(maps.Keys(s.damaged)), ", ")
	return strings.Replace(vaultIncomplete, "{}", names, 1)
}

// vaultNews tells somebody when the vault stops working, and once more when it
// works again. A small file remembers the first message over a restart. It is
// separate from the schedule, which earlier versions have to read as well.
type vaultNews struct {
	file  string
	told  bool // Somebody knows about the present failures.
	retry time.Time
	send  func(context.Context, string) error
}

const vaultNewsFile = system.DataDir + "/vault-failure"

func newVaultNews(file string, send func(context.Context, string) error) vaultNews {
	_, err := os.Lstat(file)
	return vaultNews{file: file, told: err == nil, send: send}
}

func (n *vaultNews) tell(ctx context.Context, to, status string, at, now time.Time) error {
	text := "mail_vault_failed"
	switch {
	case status == "Failed" && !n.told && to != "":
	case status == "Completed" && n.told:
		text = "mail_vault_works"
	default:
		return nil
	}
	if to != "" {
		if now.Before(n.retry) {
			return nil
		}
		// No path, account or command output leaves the server.
		if err := n.send(ctx, monitor.ComposeNotice(to, text, "{time}", at.UTC().Format(time.RFC3339))); err != nil {
			n.retry = now.Add(5 * time.Minute)
			return fmt.Errorf("cannot send mail about the recovery vault: %w", err)
		}
	}
	// On a full disk the running service still remembers what it sent.
	n.told = !n.told
	if n.told {
		return system.WriteJSON(n.file, now.UTC())
	}
	if err := os.Remove(n.file); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Service) vaultLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	news := newVaultNews(vaultNewsFile, monitor.SendNotice)
	var problems steadyLog
	for ctx.Err() == nil {
		s.vaultStuck.Store(false)
		err := recovery.RunVault(ctx)
		if ctx.Err() != nil {
			return
		}
		if !errors.Is(err, refuse.Busy) {
			cfg, unread := recovery.ReadVaultSchedule()
			status, at := cfg.Status, cfg.LastAttempt
			if err = errors.Join(err, unread); err != nil && status != "Failed" {
				// A full disk also keeps the failure out of the saved status.
				status, at = "Failed", time.Now()
				s.vaultStuck.Store(true)
			}
			problems.print(s.vaultReason(err))
			if err = news.tell(ctx, s.monitors.recipient(), status, at, time.Now()); err != nil {
				log.Print(err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.vaultWake:
		}
	}
}

// vaultReason is for the service log, which only root can read. The engine
// reports its exit status here and never its output.
func (s *Service) vaultReason(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("the recovery vault was not updated: %v\n%s", err, s.vaultProblem()))
}
