package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"time"
)

// Only the redacted status crosses the panel socket. The vault password
// remains outside the agent configuration and the vault itself.
type vaultStatus struct {
	Configured               bool
	Schedule, Status         string
	LastAttempt, LastSuccess time.Time
}
type vaultSchedule struct {
	Repo, Key, LastSlot string
	vaultStatus
}

const schedulePath = dataDir + "/vault-schedule.json"

func readVaultSchedule() (vaultSchedule, error) {
	var s vaultSchedule
	if err := private(schedulePath, false); errors.Is(err, os.ErrNotExist) {
		return s, nil
	} else if err != nil {
		return s, err
	}
	f, err := os.Open(schedulePath)
	if err != nil {
		return s, err
	}
	defer f.Close()
	if err = readJSON(f, &s); err != nil || !s.Configured || !validVaultTime(s.Schedule) {
		return s, errors.New("invalid vault schedule")
	}
	return s, nil
}

func validVaultTime(at string) bool {
	if at == "" {
		return true
	}
	value, err := time.Parse("15:04", at)
	return err == nil && value.Format("15:04") == at
}

func scheduleVault(ctx context.Context, r Repository, at string) error {
	if at == "off" {
		at = ""
	}
	if !validVaultTime(at) {
		return invalid
	}
	lock, err := acquire("vault.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err = r.snapshots(ctx); err != nil {
		return err
	}
	s, err := readVaultSchedule()
	if err != nil {
		return err
	}
	if s.Repo != r.Repo || s.Key != r.Key {
		s = vaultSchedule{Repo: r.Repo, Key: r.Key, vaultStatus: vaultStatus{Configured: true, Status: "Idle"}}
	}
	s.Schedule = at
	return writeJSON(schedulePath, s)
}

func (s *Service) vaultAction(q Request, uid uint32) (Result, error) {
	var result Result
	if uid != 0 {
		return result, denied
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
		lock, err := acquire("vault.lock")
		if err != nil {
			return result, err
		}
		defer lock.Close()
	}
	cfg, err := readVaultSchedule()
	if err != nil {
		return result, err
	}
	result.Vault = &cfg.vaultStatus
	if q.Action == "vaultStatus" {
		return result, nil
	}
	if !cfg.Configured {
		return result, missing
	}
	if cfg.Status == "Queued" || cfg.Status == "Running" {
		return result, busy
	}
	switch q.Action {
	case "vaultSchedule":
		if !validVaultTime(q.Schedule) {
			return result, invalid
		}
		cfg.Schedule = q.Schedule
	case "vaultBackup":
		cfg.Status = "Queued"
	default:
		return result, invalid
	}
	if err = writeJSON(schedulePath, cfg); err != nil {
		return result, err
	}
	notify = true
	return result, nil
}

func (v vaultSchedule) due(now time.Time) bool {
	return v.Configured && (v.Status == "Queued" || v.Schedule != "" && now.UTC().Format("15:04") >= v.Schedule && now.UTC().Format(time.DateOnly) > v.LastSlot)
}

func runVault(ctx context.Context) error {
	// Avoid creating a lock or writing anything on unconfigured servers.
	if _, err := os.Lstat(schedulePath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	lock, err := acquire("vault.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	cfg, err := readVaultSchedule()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if !cfg.due(now) {
		if cfg.Status == "Running" {
			cfg.Status = "Interrupted"
			return writeJSON(schedulePath, cfg)
		}
		return nil
	}
	if cfg.Schedule != "" && now.Format("15:04") >= cfg.Schedule {
		cfg.LastSlot = now.Format(time.DateOnly)
	}
	cfg.Status = "Running"
	cfg.LastAttempt = now
	if err = writeJSON(schedulePath, cfg); err != nil {
		return err
	}
	job, stop := context.WithTimeout(ctx, 6*time.Hour)
	defer stop()
	r, err := vaultRepository(cfg.Repo, cfg.Key)
	if err == nil {
		err = r.backupVault(job)
	}
	switch {
	case err == nil:
		cfg.Status = "Completed"
		cfg.LastSuccess = time.Now().UTC()
	case ctx.Err() != nil:
		cfg.Status = "Interrupted"
	default:
		cfg.Status = "Failed"
	}
	return errors.Join(err, writeJSON(schedulePath, cfg))
}

func (s *Service) vaultLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := runVault(ctx); err != nil && !errors.Is(err, busy) {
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

func printVaultStatus() error {
	cfg, err := readVaultSchedule()
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(cfg.vaultStatus)
}
