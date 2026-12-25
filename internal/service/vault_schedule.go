package service

import (
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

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
	for ctx.Err() == nil {
		if err := recovery.RunVault(ctx); err != nil && !errors.Is(err, refuse.Busy) {
			log.Print("vault backup unavailable, check the vault settings and storage")
			if problem := s.vaultProblem(); problem != "" {
				log.Print(problem)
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
