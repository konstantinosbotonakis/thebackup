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
	if uid != 0 {
		if err := t.repo.UAPI(ctx, "Features", "has_feature", map[string]string{"name": "sslinstall"}, nil); err != nil {
			return refuse.Denied
		}
	}
	return nil
}
