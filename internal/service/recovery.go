package service

import (
	"context"
	"errors"
	"fmt"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Offline recovery only. No overwrite, force, reseller or unrestricted flags.
// A cPanel exit status alone is not evidence that every component was restored.
func RestoreMissing(ctx context.Context, r storage.Repository, id, accepted string) error {
	if !system.Digest.MatchString(id) {
		return refuse.Invalid
	}
	if err := account.RequireAbsent(r.Name); err != nil {
		return err
	}
	if err := access.CheckOfflineConditions(r, id, accepted, true); err != nil {
		return err
	}
	points, err := r.Snapshots(ctx)
	if err != nil {
		return err
	}
	pt, ok := storage.FindPoint(points, id)
	if !ok {
		return refuse.Missing
	}
	if !fullPackage(r, pt) {
		return errors.New("full account restore requires a complete account snapshot")
	}
	dest, err := r.StageAccount(ctx, pt, system.Token())
	if err != nil {
		return err
	}
	fmt.Println("Verified recovery package:", dest)
	if err = account.RequireAbsent(r.Name); err != nil {
		return err
	}
	if err = access.CheckOfflineConditions(r, id, accepted, false); err != nil {
		return err
	}
	return offlineRestore(ctx, r, id, func() (account.Identity, error) {
		if err := account.RequireAbsent(r.Name); err != nil {
			return account.Identity{}, err
		}
		if err := access.CheckOfflineConditions(r, id, accepted, false); err != nil {
			return account.Identity{}, err
		}
		lock, err := system.Acquire("restorepkg.lock")
		if err != nil {
			return account.Identity{}, err
		}
		defer lock.Close()
		who, err := recovery.RestorePackage(ctx, r.Name, dest)
		if err != nil {
			return account.Identity{}, err
		}
		fmt.Println("Account exists. Review the cPanel transfer report for skipped components before accepting recovery.")
		return who, nil
	})
}
