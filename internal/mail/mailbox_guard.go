package mail

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Optional Exim redirect router. Exim needs directory search permission only.
// A pending marker survives a service restart and contains no address or key.
const guardDir = "/var/lib/thebackup-incoming"

var GuardUnavailable = errors.New("Exim could not confirm the temporary delivery block. Check the incoming mail router in WHM before recreating this address.")

type mailGuard struct{ address, path, owner string }

func IncomingGuard(r storage.Repository, saved MailboxSettings) mailGuard {
	address := saved.Address
	key := fmt.Sprintf("%X", sha256.Sum256([]byte(address)))
	return mailGuard{address, filepath.Join(guardDir, key), system.ReviewDigest([]any{r.ID, r.Identity, saved})}
}

func guardReady() bool {
	st, err := os.Lstat(guardDir)
	return err == nil && st.IsDir() && st.Mode().Perm() == 0711 && st.Sys().(*syscall.Stat_t).Uid == 0
}

func (g mailGuard) pending() (bool, error) {
	err := system.Private(g.path, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !guardReady() {
		return false, GuardUnavailable
	}
	data, err := os.ReadFile(g.path)
	if err != nil || string(data) != g.owner {
		return false, GuardUnavailable
	}
	return true, nil
}

func (g mailGuard) Place() error {
	if !guardReady() {
		return GuardUnavailable
	}
	f, err := os.CreateTemp(guardDir, ".new-")
	if err != nil {
		return GuardUnavailable
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(g.owner); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil || os.Link(f.Name(), g.path) != nil {
		return GuardUnavailable
	}
	if system.SyncDir(guardDir) != nil {
		return MailboxUnverified
	}
	return nil
}

// Test a real routing decision, never send a message. An unrelated failure
// (including a permanent reject for an unknown recipient) is not sufficient.
func (g mailGuard) Verify(ctx context.Context) bool {
	if active, err := g.pending(); err != nil || !active {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out system.Bounded
	cmd := Command(ctx, "/usr/sbin/exim", "-bt", g.address)
	cmd.Stdout = &out
	var exit *exec.ExitError
	err := cmd.Run()
	return ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() == 1 &&
		strings.TrimSpace(out.String()) == g.address+" cannot be resolved at this time: TheBackup delivery check "+filepath.Base(g.path)
}

func (g mailGuard) Clear() error {
	if active, err := g.pending(); err != nil || !active || os.Remove(g.path) != nil || system.SyncDir(guardDir) != nil {
		return MailboxUnverified
	}
	return nil
}
