package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Only the redacted status crosses the panel socket. The vault password
// remains outside the agent configuration and the vault itself.
type VaultStatus struct {
	Configured               bool
	Schedule, Status         string
	LastAttempt, LastSuccess time.Time
	Problem                  string `json:",omitempty"` // Only in answers, never saved.
}
type VaultSchedule struct {
	Repo, Key, LastSlot string
	VaultStatus
}

const SchedulePath = system.DataDir + "/vault-schedule.json"

func ReadVaultSchedule() (VaultSchedule, error) {
	var s VaultSchedule
	if err := system.Private(SchedulePath, false); errors.Is(err, os.ErrNotExist) {
		return s, nil
	} else if err != nil {
		return s, err
	}
	f, err := os.Open(SchedulePath)
	if err != nil {
		return s, err
	}
	defer f.Close()
	if err = system.ReadJSON(f, &s); err != nil || !s.Configured || !ValidVaultTime(s.Schedule) {
		return s, errors.New("invalid vault schedule")
	}
	return s, nil
}

func ValidVaultTime(at string) bool {
	if at == "" {
		return true
	}
	value, err := time.Parse("15:04", at)
	return err == nil && value.Format("15:04") == at
}

func scheduleVault(ctx context.Context, r storage.Repository, at string) error {
	if at == "off" {
		at = ""
	}
	if !ValidVaultTime(at) {
		return refuse.Invalid
	}
	lock, err := system.Acquire("vault.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err = r.Snapshots(ctx); err != nil {
		return err
	}
	s, err := ReadVaultSchedule()
	if err != nil {
		return err
	}
	if s.Repo != r.Repo || s.Key != r.Key {
		s = VaultSchedule{Repo: r.Repo, Key: r.Key, VaultStatus: VaultStatus{Configured: true, Status: "Idle"}}
	}
	s.Schedule = at
	return system.WriteJSON(SchedulePath, s)
}

// Any other day is due. The last one can lie ahead when the clock was wrong.
func (v VaultSchedule) Due(now time.Time) bool {
	return v.Configured && (v.Status == "Queued" || v.Schedule != "" && now.UTC().Format("15:04") >= v.Schedule && now.UTC().Format(time.DateOnly) != v.LastSlot)
}

func RunVault(ctx context.Context) error {
	// Avoid creating a lock or writing anything on unconfigured servers.
	if _, err := os.Lstat(SchedulePath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	lock, err := system.Acquire("vault.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	cfg, err := ReadVaultSchedule()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if !cfg.Due(now) {
		if cfg.Status == "Running" {
			cfg.Status = "Interrupted"
			return system.WriteJSON(SchedulePath, cfg)
		}
		return nil
	}
	if cfg.Schedule != "" && now.Format("15:04") >= cfg.Schedule {
		cfg.LastSlot = now.Format(time.DateOnly)
	}
	cfg.Status = "Running"
	cfg.LastAttempt = now
	if err = system.WriteJSON(SchedulePath, cfg); err != nil {
		return err
	}
	job, stop := context.WithTimeout(ctx, 6*time.Hour)
	defer stop()
	r, err := vaultRepository(cfg.Repo, cfg.Key)
	if err == nil {
		err = backupVault(job, r)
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
	return errors.Join(err, system.WriteJSON(SchedulePath, cfg))
}

func printVaultStatus() error {
	cfg, err := ReadVaultSchedule()
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(cfg.VaultStatus)
}
