package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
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

func (s *Service) vaultLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	news := openNews(newsFile, monitor.SendNotice)
	damaged := slices.Sorted(maps.Keys(s.damaged))
	var problems steadyLog
	for ctx.Err() == nil {
		// Before the vault, which can take hours.
		if err := news.accounts(ctx, s.monitors.recipient(), damaged, time.Now()); err != nil {
			log.Print(err)
		}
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
				status, at = "Failed", time.Time{}
				s.vaultStuck.Store(true)
			}
			problems.print(s.vaultReason(err))
			if err = news.vault(ctx, s.monitors.recipient(), status, at, time.Now()); err != nil {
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
