package service

import (
	"context"
	"sync"
	"time"

	"thebackup/internal/mail"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Only immutable saved settings are reusable. Every page still checks the
// caller, storage policy, cPanel inventory and directory ownership. Approval
// and execution always reopen the encrypted backup.
type mailboxCache struct {
	mu    sync.Mutex
	pages map[string][]mail.MailboxSettings
}

func (cache *mailboxCache) inventory(ctx context.Context, r storage.Repository, uid uint32, q Request) ([]mail.MailboxSettings, error) {
	if cache == nil || q.Action != "mailboxReview" || !q.Paged || q.Target != "" {
		return mail.SavedMailboxes(ctx, r, q.ID)
	}
	key := system.ReviewDigest([]any{r.ID, r.Identity, r.Repo, r.ExpectedID(), q.ID, uid, q.grant})
	cache.mu.Lock()
	saved := cache.pages[key]
	cache.mu.Unlock()
	if saved != nil {
		if _, err := r.StorageArgs(ctx, []string{"dump"}); err != nil {
			return nil, err
		}
		return saved, nil
	}
	entries, err := mail.SavedMailboxes(ctx, r, q.ID)
	if err != nil || len(entries) <= mail.MailboxPageSize {
		return entries, err
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.pages == nil {
		cache.pages = make(map[string][]mail.MailboxSettings)
	}
	if len(cache.pages) < 8 && cache.pages[key] == nil {
		cache.pages[key] = entries
		time.AfterFunc(45*time.Second, func() {
			cache.mu.Lock()
			delete(cache.pages, key)
			cache.mu.Unlock()
		})
	}
	return entries, nil
}
