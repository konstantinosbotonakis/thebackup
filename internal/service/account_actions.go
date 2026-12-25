// Package service answers the pages and the command line, and runs the queue.
// Everything that a person can ask for is listed in routes.go.
package service

import (
	"context"
	"time"
)

// startRead takes the only place for reading the backups of this account.
func (t *Tenant) startRead() bool {
	select {
	case t.browsing <- struct{}{}:
		return true
	default:
		return false
	}
}

// awaitRead lets one overlapping preview wait without a server-wide place.
func (t *Tenant) awaitRead(ctx context.Context) bool {
	if !t.previewWaiting.CompareAndSwap(false, true) {
		return false
	}
	defer t.previewWaiting.Store(false)
	select {
	case t.browsing <- struct{}{}:
		return true
	case <-ctx.Done():
	case <-time.After(8 * time.Second):
	}
	return false
}
