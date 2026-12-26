package service

import (
	"context"

	"thebackup/internal/job"
	"thebackup/internal/refuse"
)

func (t *Tenant) sslAccess(uid uint32, s job.State) bool {
	return t.permits(uid, "ssl", s.SSLRecovery)
}

func (t *Tenant) authorizeSSL(ctx context.Context, uid uint32) error {
	if !t.sslAccess(uid, t.view()) {
		return refuse.Denied
	}
	if uid != 0 && !t.repo.HasFeature(ctx, "sslinstall") {
		return refuse.Denied
	}
	return nil
}
