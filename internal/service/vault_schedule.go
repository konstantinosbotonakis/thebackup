package service

import (
	"context"
	"errors"
	"log"
	"time"

	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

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

func (s *Service) vaultLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := recovery.RunVault(ctx); err != nil && !errors.Is(err, refuse.Busy) {
			log.Print("vault backup unavailable, check the vault settings and storage")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.vaultWake:
		}
	}
}
