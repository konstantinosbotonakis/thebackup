package service

import (
	"context"
	"encoding/json"
)

// legacy runs an action that has no handler of its own yet.
func (s *Service) legacy(ctx context.Context, c *call, _ Request) (Result, error) {
	var q Request
	if err := json.Unmarshal(c.body, &q); err != nil {
		return Result{}, err
	}
	q.Action, q.Account, q.lease = c.action, c.account, c.lease
	return s.dispatch(ctx, q, c.uid)
}
