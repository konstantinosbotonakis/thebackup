package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Pairing authority is local to this host. A recovery vault can recover
// paused job definitions, never permission to send or receive live accounts.
const clonePeersDir = dataDir + "/clone-peers"

var cloneLabel = regexp.MustCompile("^[a-z][a-z0-9_-]{0,31}$")

type clonePermit struct {
	Receiver          string
	Accounts          []string
	Refresh, Disabled bool
}
type clonePeer struct {
	Alias, Receiver, Version string
	Refresh, Disabled        bool
}
type cloneChoice struct {
	Name, Version string
	Refresh       bool
}

func readPrivateJSON(file string, v any) error {
	if err := private(file, false); err != nil {
		return err
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	return readJSON(f, v)
}

func cloneDir(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return private(path, true)
}

func permitFor(source string) (clonePermit, error) {
	var p clonePermit
	if !cloneLabel.MatchString(source) || private(clonePeersDir, true) != nil || readPrivateJSON(clonePeersDir+"/in-"+source, &p) != nil || !digest.MatchString(p.Receiver) || p.Disabled {
		return p, denied
	}
	return p, nil
}
func peerFor(name string) (clonePeer, error) {
	var p clonePeer
	if !cloneLabel.MatchString(name) || private(clonePeersDir, true) != nil || readPrivateJSON(clonePeersDir+"/out-"+name, &p) != nil || p.Disabled || !digest.MatchString(p.Receiver) || !digest.MatchString(p.Version) || !sshHost.MatchString(p.Alias) {
		return p, cloneUnavailable
	}
	return p, nil
}
func cloneChoices() ([]cloneChoice, error) {
	if err := private(clonePeersDir, true); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(clonePeersDir)
	if err != nil {
		return nil, err
	}
	var choices []cloneChoice
	for _, f := range entries {
		name, ok := strings.CutPrefix(f.Name(), "out-")
		if !ok {
			continue
		}
		if p, err := peerFor(name); err == nil {
			choices = append(choices, cloneChoice{name, p.Version, p.Refresh})
		}
	}
	return choices, nil
}

// The administrator pins the host and key in OpenSSH outside the panel.
// A forced command on the receiver accepts no remote command arguments.
func withClonePeer(ctx context.Context, alias string, run func(cloneWire, cloneHello) error) error {
	if !sshHost.MatchString(alias) || len(alias) > 255 {
		return cloneInvalid
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/ssh", "-T", "-S", "none", "-oBatchMode=yes", "-oForwardAgent=no", "-oForwardX11=no", "-oStrictHostKeyChecking=yes", "-oUpdateHostKeys=no", "-oPermitLocalCommand=no", "-oClearAllForwardings=yes", "-oConnectTimeout=10", "-oConnectionAttempts=1", "-oServerAliveInterval=20", "-oServerAliveCountMax=3", "-oPreferredAuthentications=publickey", "-l", "root", "--", alias, cloneCommand)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/root", "LANG=C"}
	isolate(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return cloneUnavailable
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return cloneUnavailable
	}
	defer out.Close()
	if cmd.Start() != nil {
		return cloneUnavailable
	}
	defer func() { cancel(); cmd.Wait() }()
	w := cloneWire{out, in}
	var hello cloneHello
	if w.read(&hello) != nil || hello.Protocol != cloneCommand || !digest.MatchString(hello.Receiver) {
		return cloneUnavailable
	}
	return run(w, hello)
}

func cloneCLI(ctx context.Context, args []string) error {
	if len(args) < 2 || !cloneLabel.MatchString(args[1]) {
		return cloneInvalid
	}
	name := args[1]
	if args[0] == "clone-receive" {
		if len(args) != 2 || os.Getenv("SSH_ORIGINAL_COMMAND") != cloneCommand {
			return denied
		}
		ctx, cancel := context.WithTimeout(ctx, 24*time.Hour)
		defer cancel()
		stop := context.AfterFunc(ctx, func() { os.Stdin.Close(); os.Stdout.Close() })
		defer stop()
		return receiveClone(ctx, name, cloneWire{os.Stdin, os.Stdout})
	}
	if args[0] == "clone-status" || args[0] == "clone-resolve" {
		return cloneReceiptCLI(args)
	}
	if err := cloneDir(clonePeersDir); err != nil {
		return err
	}
	lock, err := acquire("clone-pairing.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	switch args[0] {
	case "clone-allow":
		names := args[2:]
		refresh := len(names) > 0 && names[0] == "--refresh"
		if refresh {
			names = names[1:]
		}
		if len(names) == 0 {
			return cloneInvalid
		}
		for _, n := range names {
			if !username.MatchString(n) || n == "root" {
				return cloneInvalid
			}
		}
		p := clonePermit{Receiver: token(), Accounts: normalized(names), Refresh: refresh}
		file := filepath.Join(clonePeersDir, "in-"+name)
		var old clonePermit
		if e := readPrivateJSON(file, &old); e == nil {
			if !digest.MatchString(old.Receiver) {
				return invalid
			}
			p.Receiver = old.Receiver
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if err = writeJSON(file, p); err != nil {
			return err
		}
		fmt.Printf("Receiver %s paired for %d accounts. Restrict its dedicated key to the clone-receive command.\n", name, len(p.Accounts))
		return nil
	case "clone-deny":
		if len(args) != 2 {
			return invalid
		}
		p, e := permitFor(name)
		if e != nil {
			return e
		}
		p.Disabled = true
		return writeJSON(clonePeersDir+"/in-"+name, p)
	case "clone-add":
		if len(args) != 3 {
			return invalid
		}
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		return withClonePeer(ctx, args[2], func(w cloneWire, h cloneHello) error {
			if err := w.send(cloneRequest{}); err != nil {
				return cloneUnavailable
			}
			return writeJSON(clonePeersDir+"/out-"+name, clonePeer{Alias: args[2], Receiver: h.Receiver, Refresh: h.Refresh, Version: token()})
		})
	case "clone-disable":
		if len(args) != 2 {
			return invalid
		}
		p, e := peerFor(name)
		if e != nil {
			return e
		}
		p.Disabled = true
		return writeJSON(clonePeersDir+"/out-"+name, p)
	}
	return invalid
}

func (p clonePermit) accepts(q cloneRequest) bool {
	return q.Receiver == p.Receiver && digest.MatchString(q.Source) && digest.MatchString(q.Run) && username.MatchString(q.Account) && q.Account != "root" && slices.Contains(p.Accounts, q.Account) && (!q.Refresh || p.Refresh) && validCloneDefaults(q.Owner, q.Package) && zoneName(q.Domain)
}

func cloneReceiptCLI(args []string) error {
	if len(args) < 3 || !username.MatchString(args[2]) || args[2] == "root" {
		return invalid
	}
	name := args[2]
	lock, err := acquire("clone-" + name + ".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	file := cloneReceiptPath(name)
	var r cloneReceipt
	if readPrivateJSON(file, &r) != nil || r.Origin != args[1] {
		return missing
	}
	if args[0] == "clone-status" && len(args) == 3 {
		return json.NewEncoder(os.Stdout).Encode(r)
	}
	if len(args) != 5 || args[0] != "clone-resolve" || args[3] != r.Run || !r.Pending || !digest.MatchString(r.Run) {
		return invalid
	}
	switch args[4] {
	case "--confirm-no-account":
		if r.Target.Name != "" || requireAbsent(name) != nil {
			return cloneConflict
		}
	case "--confirm-verified":
		who, d, e := accountMetadata(name)
		if e != nil || d.Domain != r.Domain || !cloneDomainMatches(d.Domain, name) || r.Target.Name != "" && who != r.Target {
			return cloneConflict
		}
		r.Target = who
		r.Owner = d.Owner
	default:
		return invalid
	}
	if r.Staging {
		if err = releaseClonePackage(filepath.Join(filepath.Dir(file), "cpmove-"+name+".tar")); err != nil {
			return err
		}
	}
	r.Pending, r.Staging = false, false
	r.Checked = time.Now().UTC()
	return writeJSON(file, r)
}
