package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cgi"
	"os"
	"os/signal"
	"os/user"
	"slices"
	"strings"
	"syscall"
	"time"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, changed) {
			os.Exit(4)
		}
		if errors.Is(err, omitted) {
			os.Exit(3)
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
		fmt.Println(version)
		return nil
	case "panel":
		u, err := user.Current()
		if err != nil || u.Username != os.Getenv("REMOTE_USER") {
			return denied
		}
		return cgi.Serve(http.HandlerFunc(panel))
	case "file-worker":
		return runFileWorker(args)
	case "extract":
		if os.Geteuid() == 0 || len(args) != 4 {
			return denied
		}
		return extract(os.Stdin, args[1], args[2], args[3])
	case "ctl":
		body, err := controlBody(args[1:])
		if err != nil {
			return err
		}
		resp, err := call(context.Background(), body, "")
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
		return denied
	}
	syscall.Umask(0077)
	for _, p := range []string{configDir, dataDir} {
		if err := private(p, true); err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch args[0] {
	case "update":
		return updateCommand(ctx, args[1:])
	case "clone-receive", "clone-allow", "clone-deny", "clone-add", "clone-disable", "clone-status", "clone-resolve":
		return cloneCLI(ctx, args)
	case "reset-root-mfa":
		if len(args) != 2 || args[1] != "--confirm-lost-device" {
			return invalid
		}
		return resetRootFactor()
	case "serve", "enrol", "enrol-directory", "add-copy":
		lockName := "enrol.lock"
		if args[0] == "serve" {
			lockName = "serve.lock"
		}
		lock, err := acquire(lockName)
		if err != nil {
			return err
		}
		defer lock.Close()
		if args[0] == "serve" {
			if len(args) == 1 {
				return serve(ctx, nil)
			}
			outside := func(name string) bool {
				name = strings.TrimPrefix(name, "+")
				return name == "root" || !username.MatchString(name)
			}
			if len(args) < 3 || args[1] != "--pilot" || slices.ContainsFunc(args[2:], outside) {
				return invalid
			}
			return serve(ctx, args[2:])
		}
		encrypt := args[len(args)-1] == "--encrypt"
		if encrypt {
			args = args[:len(args)-1]
		}
		if args[0] == "add-copy" {
			if len(args) != 4 {
				return invalid
			}
			return addCopy(ctx, args[1], args[2], args[3], encrypt)
		}
		if args[0] == "enrol-directory" {
			if len(args) != 4 {
				return invalid
			}
			return enrolDirectory(ctx, args[1], args[2], args[3], encrypt)
		}
		if len(args) != 3 && (len(args) != 4 || args[3] != "--reseller") {
			return invalid
		}
		return enrol(ctx, args[1], args[2], len(args) == 4, encrypt)
	case "recovery":
		return recoveryCommand(ctx, args[1:])
	case "vault":
		return vault(ctx, args[1:])
	case "locked-sets", "locked-points", "recover-locked":
		return protectedCommand(ctx, args)
	case "points", "recover", "archive", "restore-missing":
		if len(args) < 2 {
			return invalid
		}
		a, err := loadAccount(args[1])
		if err != nil {
			return err
		}
		r, err := repository(a)
		if err != nil {
			return err
		}
		var format archiveFormat
		if args[0] == "archive" && len(args) >= 4 {
			switch args[len(args)-1] {
			case "--tar":
				format = plainTar
			case "--gzip":
				format = gzipTar
			}
			if format != "" {
				args = args[:len(args)-1]
			}
		}
		var accepted string
		if args[0] == "restore-missing" {
			if len(args) >= 6 && args[len(args)-2] == "--accept-conditions" {
				accepted = args[len(args)-1]
				if !digest.MatchString(accepted) {
					return invalid
				}
				args = args[:len(args)-2]
			}
			if a.Directory != "" || len(args) < 4 || len(args) > 5 || args[len(args)-1] != "--confirm-new-account" {
				return invalid
			}
			args = args[:len(args)-1]
		}
		if (args[0] == "points" && len(args) == 3) || (args[0] != "points" && len(args) == 4) {
			label := args[len(args)-1]
			match := false
			for _, cp := range a.Copies {
				if cp.Label == label {
					r = r.secondary(cp)
					match = true
					break
				}
			}
			if !match {
				return missing
			}
			args = args[:len(args)-1]
		}
		if err = private(r.Key, false); err != nil {
			return err
		}
		if args[0] == "points" {
			if len(args) != 2 {
				return invalid
			}
			pts, err := r.snapshots(ctx)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(pts)
		}
		if args[0] == "restore-missing" {
			return r.restoreMissing(ctx, args[2], accepted)
		}
		if len(args) != 3 {
			return invalid
		}
		if args[0] == "archive" {
			pts, err := r.snapshots(ctx)
			if err != nil {
				return err
			}
			pt, ok := findPoint(pts, args[2])
			if !ok {
				return missing
			}
			dest, err := r.exportArchive(ctx, pt, format)
			if err != nil {
				return err
			}
			fmt.Println(dest)
			return nil
		}
		dest, err := r.recover(ctx, args[2])
		if err != nil {
			return err
		}
		fmt.Println(dest)
		return nil
	}
	return invalid
}

func call(ctx context.Context, body io.Reader, panelID string) (*http.Response, error) {
	data, err := io.ReadAll(io.LimitReader(body, 16385))
	if err != nil || len(data) > 16384 {
		return nil, invalid
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://localhost/", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if panelID != "" {
		req.Header.Set("X-TheBackup-Panel", panelID)
	}
	tr := http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		for {
			c, err := new(net.Dialer).DialContext(ctx, "unix", socket)
			// The waiting line is full. Somebody else may be flooding it.
			if !errors.Is(err, syscall.EAGAIN) || !pauseFor(ctx, 5*time.Millisecond) {
				return c, err
			}
		}
	}}
	return tr.RoundTrip(req)
}
