// Command thebackup backs up and restores cPanel accounts. It is the service,
// the program behind the pages and the command line in one.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cgi"
	"os"
	"os/signal"
	"os/user"
	"slices"
	"strings"
	"syscall"

	"thebackup/internal/account"
	"thebackup/internal/clone"
	"thebackup/internal/files"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/service"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/update"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, files.Changed) {
			os.Exit(4)
		}
		if errors.Is(err, system.Omitted) {
			os.Exit(3)
		}
		if errors.Is(err, system.AccountFull) {
			os.Exit(5)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: thebackup version | update [--check|--now] | panel | ctl [--verify|--code-fd 3] | serve | clone-add LABEL SSH_ALIAS | clone-disable LABEL | clone-allow SOURCE [--refresh] USER... | clone-deny SOURCE | clone-status SOURCE USER | clone-resolve SOURCE USER RUN --confirm-verified|--confirm-no-account | reset-root-mfa --confirm-lost-device | enrol USER REPOSITORY [--reseller] [--encrypt] | enrol-directory NAME PATH REPOSITORY [--encrypt] | add-copy USER LABEL REPOSITORY [--encrypt] | locked-sets USER [LABEL] | locked-points USER SET [LABEL] | recover-locked USER SET SNAPSHOT [LABEL] | points USER [LABEL] | recover USER SNAPSHOT [LABEL] | archive USER SNAPSHOT [LABEL] [--tar|--gzip] | restore-missing USER SNAPSHOT [LABEL] --confirm-new-account [--accept-conditions REVIEW] | vault init|backup|points|inspect|recover|import REPO PASSWORD_FILE [SNAPSHOT] [--confirm-empty-host] | vault schedule REPO PASSWORD_FILE HH:MM|off | vault status | recovery status | recovery rebuild NAME LABEL --confirm-new-primary | recovery activate NAME --confirm-resume|--confirm-rebind REVIEW")
	}
	switch args[0] {
	case "version":
		fmt.Println(system.Version)
		return nil
	case "panel":
		u, err := user.Current()
		if err != nil || u.Username != os.Getenv("REMOTE_USER") {
			return refuse.Denied
		}
		return cgi.Serve(http.HandlerFunc(service.ServePanel))
	case "file-worker":
		return files.RunFileWorker(args)
	case "extract":
		if os.Geteuid() == 0 || len(args) != 4 {
			return refuse.Denied
		}
		return system.Extract(os.Stdin, args[1], args[2], args[3])
	case "ctl":
		body, err := service.ControlBody(args[1:])
		if err != nil {
			return err
		}
		resp, err := service.Call(context.Background(), body, "")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if _, err = io.Copy(os.Stdout, resp.Body); err != nil {
			return err
		}
		if resp.StatusCode != 200 {
			return errors.New(resp.Status)
		}
		return nil
	}
	if os.Geteuid() != 0 {
		return refuse.Denied
	}
	syscall.Umask(0077)
	for _, p := range []string{system.ConfigDir, system.DataDir} {
		if err := system.Private(p, true); err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch args[0] {
	case "update":
		return update.Command(ctx, args[1:])
	case "clone-receive", "clone-allow", "clone-deny", "clone-add", "clone-disable", "clone-status", "clone-resolve":
		return clone.Command(ctx, args)
	case "reset-root-mfa":
		if len(args) != 2 || args[1] != "--confirm-lost-device" {
			return refuse.Invalid
		}
		return service.ResetRootFactor()
	case "serve", "enrol", "enrol-directory", "add-copy":
		lockName := "enrol.lock"
		if args[0] == "serve" {
			lockName = "serve.lock"
		}
		lock, err := system.Acquire(lockName)
		if err != nil {
			return err
		}
		defer lock.Close()
		if args[0] == "serve" {
			if len(args) == 1 {
				return service.Serve(ctx, nil)
			}
			outside := func(name string) bool {
				name = strings.TrimPrefix(name, "+")
				return name == "root" || !system.Username.MatchString(name)
			}
			if len(args) < 3 || args[1] != "--pilot" || slices.ContainsFunc(args[2:], outside) {
				return refuse.Invalid
			}
			return service.Serve(ctx, args[2:])
		}
		encrypt := args[len(args)-1] == "--encrypt"
		if encrypt {
			args = args[:len(args)-1]
		}
		if args[0] == "add-copy" {
			if len(args) != 4 {
				return refuse.Invalid
			}
			return storage.AddCopy(ctx, args[1], args[2], args[3], encrypt)
		}
		if args[0] == "enrol-directory" {
			if len(args) != 4 {
				return refuse.Invalid
			}
			return storage.EnrolDirectory(ctx, args[1], args[2], args[3], encrypt)
		}
		if len(args) != 3 && (len(args) != 4 || args[3] != "--reseller") {
			return refuse.Invalid
		}
		return service.Enrol(ctx, args[1], args[2], len(args) == 4, encrypt)
	case "recovery":
		return recovery.Command(ctx, args[1:])
	case "vault":
		return recovery.Vault(ctx, args[1:])
	case "locked-sets", "locked-points", "recover-locked":
		return storage.ProtectedCommand(ctx, args)
	case "points", "recover", "archive", "restore-missing":
		if len(args) < 2 {
			return refuse.Invalid
		}
		a, err := account.LoadAccount(args[1])
		if err != nil {
			return err
		}
		r, err := storage.For(a)
		if err != nil {
			return err
		}
		var format plan.ArchiveFormat
		if args[0] == "archive" && len(args) >= 4 {
			switch args[len(args)-1] {
			case "--tar":
				format = plan.PlainTar
			case "--gzip":
				format = plan.GzipTar
			}
			if format != "" {
				args = args[:len(args)-1]
			}
		}
		var accepted string
		if args[0] == "restore-missing" {
			if len(args) >= 6 && args[len(args)-2] == "--accept-conditions" {
				accepted = args[len(args)-1]
				if !system.Digest.MatchString(accepted) {
					return refuse.Invalid
				}
				args = args[:len(args)-2]
			}
			if a.Directory != "" || len(args) < 4 || len(args) > 5 || args[len(args)-1] != "--confirm-new-account" {
				return refuse.Invalid
			}
			args = args[:len(args)-1]
		}
		if (args[0] == "points" && len(args) == 3) || (args[0] != "points" && len(args) == 4) {
			label := args[len(args)-1]
			match := false
			for _, cp := range a.Copies {
				if cp.Label == label {
					r = r.Secondary(cp)
					match = true
					break
				}
			}
			if !match {
				return refuse.Missing
			}
			args = args[:len(args)-1]
		}
		if err = system.Private(r.Key, false); err != nil {
			return err
		}
		if args[0] == "points" {
			if len(args) != 2 {
				return refuse.Invalid
			}
			pts, err := r.Snapshots(ctx)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(pts)
		}
		if args[0] == "restore-missing" {
			return service.RestoreMissing(ctx, r, args[2], accepted)
		}
		if len(args) != 3 {
			return refuse.Invalid
		}
		if args[0] == "archive" {
			pts, err := r.Snapshots(ctx)
			if err != nil {
				return err
			}
			pt, ok := storage.FindPoint(pts, args[2])
			if !ok {
				return refuse.Missing
			}
			dest, err := r.ExportArchive(ctx, pt, format)
			if err != nil {
				return err
			}
			fmt.Println(dest)
			return nil
		}
		dest, err := r.Recover(ctx, args[2])
		if err != nil {
			return err
		}
		fmt.Println(dest)
		return nil
	}
	return refuse.Invalid
}
