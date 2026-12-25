package service

import (
	"context"
	"os"
)

type historyFile struct{ HistoryID, Target, Approval, ID, Path string }

func (s *Service) downloadHistory(ctx context.Context, c *call, in historyFile) (*os.File, string, error) {
	if t := s.registry()[c.account]; c.uid != 0 || t == nil {
		return nil, "", noEntry
	} else if _, file, name, err := s.historyRead(ctx, t, Request{Action: c.action, Account: c.account, HistoryID: in.HistoryID, Target: in.Target, Approval: in.Approval, ID: in.ID, Path: in.Path}, 0); err == nil {
		return file, name, nil
	}
	return nil, "", noDownload
}
