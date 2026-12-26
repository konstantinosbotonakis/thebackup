// Package cron restores scheduled commands.
package cron

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

const UndoLifetime = 24 * time.Hour

var Rejected = errors.New("the system did not accept the cron table")

func Identity(a account.Account) error {
	who, _, err := account.Identify(a.Name)
	if err != nil || who != a.Identity || who.UID == 0 {
		return refuse.Denied
	}
	return nil
}

func SavedCron(ctx context.Context, r storage.Repository, point string) (Table, error) {
	// Only the regular table named for this account can supply commands.
	// An absent component is not an instruction to erase a schedule.
	var file string
	var node storage.Node
	err := refuse.Missing
	for _, name := range r.Names() {
		file = "cron/" + name
		if node, err = r.Entry(ctx, point, file); !errors.Is(err, refuse.Missing) {
			break
		}
	}
	if err != nil {
		return Table{}, err
	}
	if node.Type != "file" || node.Size < 0 {
		return Table{}, refuse.Missing
	}
	if node.Size > maxCronBytes {
		return Table{}, refuse.TooLarge
	}
	var raw system.Bounded
	if err = r.Run(ctx, r.Work, &raw, "dump", point, "/"+file); err != nil {
		return Table{}, err
	}
	if int64(raw.Len()) != node.Size {
		return Table{}, BadCron
	}
	return Table{true, raw.String()}, nil
}

// Use the system's user-table installer, never a shell or the spool files.
// Newer Cronie saves an additional copy in the caller's cache. Confine it
// to the worker's private temporary directory and remove it after the call.
func Crontab(ctx context.Context, r storage.Repository, write *Table) (Table, error) {
	if err := Identity(r.Account); err != nil {
		return Table{}, err
	}
	dir, err := os.MkdirTemp(r.Work, "cronwork-")
	if err != nil {
		return Table{}, err
	}
	defer os.RemoveAll(dir)
	op := "-l"
	if write != nil {
		op = "-"
		if !write.Present {
			op = "-r"
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/crontab", "-u", r.Name, op)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + dir, "XDG_CACHE_HOME=" + dir, "TMPDIR=" + dir}
	if op == "-" {
		cmd.Stdin = strings.NewReader(write.Text)
	}
	var output, diagnostic system.Bounded
	cmd.Stdout = &output
	cmd.Stderr = &diagnostic
	system.Isolate(cmd)
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return Table{}, ctx.Err()
		}
		var exit *exec.ExitError
		if write == nil && errors.As(err, &exit) && exit.ExitCode() == 1 && output.Len() == 0 && strings.TrimSpace(diagnostic.String()) == "no crontab for "+r.Name {
			return Table{}, nil
		}
		return Table{}, Rejected
	}
	if write != nil {
		return Table{}, nil
	}
	if output.Len() > maxCronBytes {
		return Table{}, refuse.TooLarge
	}
	return Table{true, output.String()}, nil
}

func LoginShell(name string) (string, error) {
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if fields := strings.Split(line, ":"); len(fields) == 7 && fields[0] == name {
			return fields[6], nil
		}
	}
	return "", refuse.Missing
}

type cronHistory struct {
	Before Table
	After  string
}

func SaveCronUndo(r storage.Repository, id string, before, after Table) error {
	return r.SaveUndo("cron", id, cronHistory{before, system.ReviewDigest(after)})
}
func LoadCronUndo(r storage.Repository, id string) (cronHistory, error) {
	var h cronHistory
	err := r.LoadUndo("cron", id, &h)
	return h, err
}
