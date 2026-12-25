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

func (s *Service) showVault(context.Context, *call, noInput) (Result, error) {
	cfg, err := recovery.ReadVaultSchedule()
	cfg.Problem = s.vaultProblem()
	if s.vaultStuck.Load() {
		cfg.Status = "Failed"
	}
	return Result{Vault: &cfg.VaultStatus}, err
}

type clockTime struct{ Schedule string }

func (s *Service) scheduleVault(_ context.Context, _ *call, in clockTime) (Result, error) {
	return s.changeVault(func(v *recovery.VaultStatus) error {
		if !recovery.ValidVaultTime(in.Schedule) {
			return refuse.Invalid
		}
		v.Schedule = in.Schedule
		return nil
	})
}

func (s *Service) backupVault(context.Context, *call, noInput) (Result, error) {
	return s.changeVault(func(v *recovery.VaultStatus) error {
		v.Status = "Queued"
		return nil
	})
}

func (s *Service) changeVault(edit func(*recovery.VaultStatus) error) (Result, error) {
	lock, err := system.Acquire("vault.lock")
	if err != nil {
		return Result{}, err
	}
	// The loop needs the lock too. Wake it after giving the lock back.
	saved := false
	defer func() {
		lock.Close()
		if saved {
			select {
			case s.vaultWake <- struct{}{}:
			default:
			}
		}
	}()
	cfg, err := recovery.ReadVaultSchedule()
	if err != nil {
		return Result{}, err
	}
	if !cfg.Configured {
		return Result{}, refuse.Missing
	}
	if cfg.Status == "Queued" || cfg.Status == "Running" {
		return Result{}, refuse.Busy
	}
	if err = edit(&cfg.VaultStatus); err != nil {
		return Result{}, err
	}
	if err = system.WriteJSON(recovery.SchedulePath, cfg); err != nil {
		return Result{}, err
	}
	saved = true
	cfg.Problem = s.vaultProblem()
	return Result{Vault: &cfg.VaultStatus}, nil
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
