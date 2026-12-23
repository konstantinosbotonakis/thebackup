package main

import (
	"errors"
	"time"
)

type BatchResult struct {
	Account string
	Queued  bool
	Reason  string
}

// Validate every target before the first enqueue. One busy account does
// not block the rest. Persist each job separately and report every result.
func (s *Service) batch(q Request, uid uint32) (Result, error) {
	var res Result
	if uid != 0 {
		return res, denied
	}
	if len(q.Targets) == 0 || len(q.Targets) > 200 {
		return res, invalid
	}
	tenants := s.registry()
	seen := make(map[string]bool, len(q.Targets))
	for _, name := range q.Targets {
		if seen[name] || tenants[name] == nil {
			return res, invalid
		}
		seen[name] = true
	}
	action := "backup"
	if q.Action == "batchCheck" {
		action = "check"
	}
	for _, name := range q.Targets {
		item := BatchResult{Account: name}
		err := tenants[name].request(Request{Action: action}, uid, "Administrator", time.Now())
		switch {
		case err == nil:
			item.Queued = true
		case errors.Is(err, busy):
			item.Reason = "Already busy"
		default:
			item.Reason = "Could not queue job"
		}
		res.Batch = append(res.Batch, item)
	}
	s.signal()
	return res, nil
}
