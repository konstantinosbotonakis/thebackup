package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/system"
)

// The icon in cPanel follows a feature override of the account. Accounts
// without backups never get one, so their cPanel files stay as they are.
const (
	iconFeature    = "/usr/local/cpanel/whostmgr/addonfeatures/thebackup"
	iconOverride   = "FEATURE-THEBACKUP="
	iconOverrideOn = "1"
)

// Customers can bring back what they broke. Backups on demand, DNS, SSL, cron
// and FTP need a separate decision of the administrator.
func allowCustomer(s *job.State) {
	s.OriginalRestore, s.MailRecovery = true, true
	s.DatabaseRecovery, s.MySQLReplace = true, true
	s.PostgresRecovery, s.PostgresReplace = true, true
}

// An account that is off keeps its icon while it still has backups.
func (t *Tenant) showsIcon() bool {
	if t.repo.Directory != "" || t.repo.Held != nil {
		return false
	}
	who, _, err := account.Metadata(t.repo.Name)
	if err != nil || who != t.repo.Identity {
		return false
	}
	state := t.view()
	return !state.Off || len(state.Points) > 0
}

// iconSetting returns the override, or nothing without one.
func iconSetting(name string) (string, error) {
	f, err := os.Open("/var/cpanel/users/" + name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		if v, ok := strings.CutPrefix(lines.Text(), iconOverride); ok {
			return v, nil
		}
	}
	return "", lines.Err()
}

func setIcon(ctx context.Context, name string, on bool) error {
	fn, features := "remove_override_features_for_user", `["thebackup"]`
	if on {
		fn, features = "add_override_features_for_user", `{"thebackup":"1"}`
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/bin/whmapi1", "--output=json", fn, "user="+name, "features="+features)
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	system.Isolate(cmd)
	var out system.Bounded
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return err
	}
	var reply struct {
		Metadata struct {
			Result int
			Reason string
		}
	}
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
		return err
	}
	if reply.Metadata.Result != 1 {
		return errors.New(reply.Metadata.Reason)
	}
	return nil
}

// updateIcons only writes where the wish and cPanel differ. An administrator
// can hide the icon of one account with a feature override of 0.
func (s *Service) updateIcons(ctx context.Context) {
	if _, err := os.Stat(iconFeature); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("cannot check the cPanel icon: %v", err)
		}
		return
	}
	tenants := s.registry()
	names, err := groupNames(tenants, true)
	if err != nil {
		log.Printf("cannot update the cPanel icons: %v", err)
		return
	}
	for _, name := range names {
		if ctx.Err() != nil {
			return
		}
		now, err := iconSetting(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		t := tenants[name]
		want := t != nil && t.showsIcon()
		if err == nil && (now == "" && want || now == iconOverrideOn && !want) {
			err = setIcon(ctx, name, want)
		}
		if err != nil {
			log.Printf("cannot update the cPanel icon of %s: %v", name, err)
		}
	}
}
