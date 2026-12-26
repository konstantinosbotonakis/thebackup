package clone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Pairing authority is local to this host. A recovery vault can recover
// paused job definitions, never permission to send or receive live accounts.
const clonePeersDir = system.DataDir + "/clone-peers"

type clonePermit struct {
	Receiver          string
	Accounts          []string
	Refresh, Disabled bool
}
type clonePeer struct {
	Alias, Receiver, Version string
	Refresh, Disabled        bool
}
type Choice struct {
	Name, Version string
	Refresh       bool
}

func cloneDir(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return system.Private(path, true)
}

func permitFor(source string) (clonePermit, error) {
	var p clonePermit
	if !groups.CloneLabel.MatchString(source) || system.Private(clonePeersDir, true) != nil || system.ReadPrivateJSON(clonePeersDir+"/in-"+source, &p) != nil || !system.Digest.MatchString(p.Receiver) || p.Disabled {
		return p, refuse.Denied
	}
	return p, nil
}
func peerFor(name string) (clonePeer, error) {
	var p clonePeer
	if !groups.CloneLabel.MatchString(name) || system.Private(clonePeersDir, true) != nil || system.ReadPrivateJSON(clonePeersDir+"/out-"+name, &p) != nil || p.Disabled || !system.Digest.MatchString(p.Receiver) || !system.Digest.MatchString(p.Version) || !storage.SSHHost.MatchString(p.Alias) {
		return p, Unavailable
	}
	return p, nil
}
func Choices() ([]Choice, error) {
	if err := system.Private(clonePeersDir, true); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(clonePeersDir)
	if err != nil {
		return nil, err
	}
	var choices []Choice
	for _, f := range entries {
		name, ok := strings.CutPrefix(f.Name(), "out-")
		if !ok {
			continue
		}
		if p, err := peerFor(name); err == nil {
			choices = append(choices, Choice{name, p.Version, p.Refresh})
		}
	}
	return choices, nil
}

// The administrator pins the host and key in OpenSSH outside the panel.
// A forced command on the receiver accepts no remote command arguments.
func WithClonePeer(ctx context.Context, alias string, run func(Wire, Hello) error) error {
	if !storage.SSHHost.MatchString(alias) || len(alias) > 255 {
		return groups.CloneInvalid
	}
	err := connect(ctx, alias, cloneCommand, run)
	if err == errors.ErrUnsupported {
		err = connect(ctx, alias, cloneCommandOld, run)
	}
	if err == errors.ErrUnsupported {
		return Unavailable
	}
	return err
}

// connect answers ErrUnsupported when the receiver does not know the command.
func connect(ctx context.Context, alias, command string, run func(Wire, Hello) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/ssh", "-T", "-S", "none", "-oBatchMode=yes", "-oForwardAgent=no", "-oForwardX11=no", "-oStrictHostKeyChecking=yes", "-oUpdateHostKeys=no", "-oPermitLocalCommand=no", "-oClearAllForwardings=yes", "-oConnectTimeout=10", "-oConnectionAttempts=1", "-oServerAliveInterval=20", "-oServerAliveCountMax=3", "-oPreferredAuthentications=publickey", "-l", "root", "--", alias, command)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/root", "LANG=C"}
	system.Isolate(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return Unavailable
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return Unavailable
	}
	defer out.Close()
	if cmd.Start() != nil {
		return Unavailable
	}
	defer func() { cancel(); cmd.Wait() }()
	w := Wire{out, in}
	var hello Hello
	if err = w.Receive(&hello); err != nil {
		// ssh itself ends with 255 when it cannot connect or sign in.
		if in.Close(); errors.Is(err, io.EOF) && cmd.Wait() != nil && cmd.ProcessState.ExitCode() == 1 {
			return errors.ErrUnsupported
		}
		return Unavailable
	}
	if hello.Protocol != command || !system.Digest.MatchString(hello.Receiver) {
		return Unavailable
	}
	return run(w, hello)
}

// A source that lost its power never closes the connection. Give up long before
// the system notices, because the account stays locked until then.
var cloneIdleLimit = 10 * time.Minute

type stream struct{ *os.File }

func openStream(f *os.File) (stream, error) {
	// Go ends a program that writes to a closed standard output. When the source
	// is gone, the receiver first has to remove the readable package.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	fd := int(f.Fd())
	if err := syscall.SetNonblock(fd, true); err != nil {
		return stream{}, err
	}
	return stream{os.NewFile(uintptr(fd), f.Name())}, nil
}

func (s stream) Read(p []byte) (int, error) {
	if err := s.SetReadDeadline(time.Now().Add(cloneIdleLimit)); err != nil && !errors.Is(err, os.ErrNoDeadline) {
		return 0, err
	}
	return s.File.Read(p)
}

func Command(ctx context.Context, args []string) error {
	if len(args) < 2 || !groups.CloneLabel.MatchString(args[1]) {
		return groups.CloneInvalid
	}
	name := args[1]
	if args[0] == "clone-receive" {
		command := os.Getenv("SSH_ORIGINAL_COMMAND")
		if len(args) != 2 || command != cloneCommand && command != cloneCommandOld {
			return refuse.Denied
		}
		ctx, cancel := context.WithTimeout(ctx, 24*time.Hour)
		defer cancel()
		// sshd often uses one socket for both directions.
		in, e1 := openStream(os.Stdin)
		out, e2 := openStream(os.Stdout)
		if err := errors.Join(e1, e2); err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, func() { in.Close(); out.Close() })
		defer stop()
		return receiveClone(ctx, name, command, Wire{in, out})
	}
	if args[0] == "clone-status" || args[0] == "clone-resolve" {
		return cloneReceiptCLI(args)
	}
	if err := cloneDir(clonePeersDir); err != nil {
		return err
	}
	lock, err := system.Acquire("clone-pairing.lock")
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
			return groups.CloneInvalid
		}
		for _, n := range names {
			if !system.Username.MatchString(n) || n == "root" {
				return groups.CloneInvalid
			}
		}
		p := clonePermit{Receiver: system.Token(), Accounts: plan.Normalized(names), Refresh: refresh}
		file := filepath.Join(clonePeersDir, "in-"+name)
		var old clonePermit
		if e := system.ReadPrivateJSON(file, &old); e == nil {
			if !system.Digest.MatchString(old.Receiver) {
				return refuse.Invalid
			}
			p.Receiver = old.Receiver
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if err = system.WriteJSON(file, p); err != nil {
			return err
		}
		fmt.Printf("Receiver %s paired for %d accounts. Restrict its dedicated key to the clone-receive command.\n", name, len(p.Accounts))
		return nil
	case "clone-deny":
		if len(args) != 2 {
			return refuse.Invalid
		}
		p, e := permitFor(name)
		if e != nil {
			return e
		}
		p.Disabled = true
		return system.WriteJSON(clonePeersDir+"/in-"+name, p)
	case "clone-add":
		if len(args) != 3 {
			return refuse.Invalid
		}
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		return WithClonePeer(ctx, args[2], func(w Wire, h Hello) error {
			if err := w.Send(Request{}); err != nil {
				return Unavailable
			}
			return system.WriteJSON(clonePeersDir+"/out-"+name, clonePeer{Alias: args[2], Receiver: h.Receiver, Refresh: h.Refresh, Version: system.Token()})
		})
	case "clone-disable":
		if len(args) != 2 {
			return refuse.Invalid
		}
		p, e := peerFor(name)
		if e != nil {
			return e
		}
		p.Disabled = true
		return system.WriteJSON(clonePeersDir+"/out-"+name, p)
	}
	return refuse.Invalid
}

func (p clonePermit) accepts(q Request) bool {
	return q.Receiver == p.Receiver && system.Digest.MatchString(q.Source) && system.Digest.MatchString(q.Run) && system.Username.MatchString(q.Account) && q.Account != "root" && slices.Contains(p.Accounts, q.Account) && (!q.Refresh || p.Refresh) && groups.ValidCloneDefaults(q.Owner, q.Package) && plan.ZoneName(q.Domain)
}

func cloneReceiptCLI(args []string) error {
	if len(args) < 3 || !system.Username.MatchString(args[2]) || args[2] == "root" {
		return refuse.Invalid
	}
	name := args[2]
	lock, err := system.Acquire("clone-" + name + ".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	file := cloneReceiptPath(name)
	var r cloneReceipt
	if system.ReadPrivateJSON(file, &r) != nil || r.Origin != args[1] {
		return refuse.Missing
	}
	if args[0] == "clone-status" && len(args) == 3 {
		return json.NewEncoder(os.Stdout).Encode(r)
	}
	if len(args) != 5 || args[0] != "clone-resolve" || args[3] != r.Run || !r.Pending || !system.Digest.MatchString(r.Run) {
		return refuse.Invalid
	}
	switch args[4] {
	case "--confirm-no-account":
		if r.Target.Name != "" || account.RequireAbsent(name) != nil {
			return Conflict
		}
	case "--confirm-verified":
		who, d, e := account.Metadata(name)
		if e != nil || d.Domain != r.Domain || !cloneDomainMatches(d.Domain, name) || r.Target.Name != "" && who != r.Target {
			return Conflict
		}
		r.Target = who
		r.Owner = d.Owner
	default:
		return refuse.Invalid
	}
	if r.Staging {
		if err = releaseClonePackage(filepath.Join(filepath.Dir(file), "cpmove-"+name+".tar")); err != nil {
			return err
		}
	}
	r.Pending, r.Staging = false, false
	r.Checked = time.Now().UTC()
	return system.WriteJSON(file, r)
}
