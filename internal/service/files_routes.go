package service

import (
	"context"
	"os"
	"time"
)

type jobInput struct{ ID string }

// fetch hands over a finished download, also after its account was put on hold.
func (s *Service) fetch(_ context.Context, c *call, in jobInput) (*os.File, string, error) {
	t := s.registry()[c.account]
	if t == nil || t.storageRepo().Role(c.uid) == "" {
		return nil, "", noEntry
	}
	c.tenant, c.grant = t, t.grantStamp(c.uid)
	file, name, err := t.download(in.ID, c.uid, time.Now())
	if err != nil {
		return nil, "", noDownload
	}
	return file, name, nil
}
