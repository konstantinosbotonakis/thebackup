package storage

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"thebackup/internal/refuse"
	"thebackup/internal/system"

	"github.com/pkg/sftp"
)

type sftpAddress struct{ host, user, port, Dir string }

var SSHHost = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)
var sshUser = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_+.-]*(@[a-zA-Z0-9_][a-zA-Z0-9_.-]*)?$`)

// Match restic's two address forms. In URL form the first slash separates
// the host from the path, so an absolute path starts with two slashes.
func ParseSFTP(repo string) (sftpAddress, error) {
	var a sftpAddress
	switch {
	case strings.HasPrefix(repo, "sftp://"):
		u, err := url.Parse(repo)
		if err != nil || u.Host == "" || u.Path == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(u.Host, ":") {
			return a, refuse.Invalid
		}
		if u.User != nil {
			a.user = u.User.Username()
			if _, pass := u.User.Password(); pass || a.user == "" {
				return a, refuse.Invalid
			}
		}
		a.host, a.port, a.Dir = u.Hostname(), u.Port(), u.Path[1:]
	case strings.HasPrefix(repo, "sftp:"):
		dest, dir, ok := strings.Cut(repo[5:], ":")
		if !ok {
			return a, refuse.Invalid
		}
		a.host, a.Dir = dest, dir
		if i := strings.LastIndexByte(dest, '@'); i >= 0 {
			if i == 0 {
				return a, refuse.Invalid
			}
			a.user, a.host = dest[:i], dest[i+1:]
		}
	default:
		return a, refuse.Invalid
	}
	if a.port != "" {
		if p, err := strconv.ParseUint(a.port, 10, 16); err != nil || p == 0 {
			return a, refuse.Invalid
		}
	}
	if !SSHHost.MatchString(a.host) && net.ParseIP(a.host) == nil || a.user != "" && !sshUser.MatchString(a.user) ||
		a.Dir == "" || len(a.Dir) > 4096 || strings.IndexFunc(a.Dir, unicode.IsControl) >= 0 ||
		strings.HasPrefix(a.Dir, "~") || a.Dir == ".." || strings.HasPrefix(a.Dir, "../") || path.Clean(a.Dir) != a.Dir {
		return a, refuse.Invalid
	}
	return a, nil
}

// OpenSFTP starts root's own ssh client, without a remote shell, command
// interpolation or moving credentials into the panel or the logs.
func OpenSFTP(ctx context.Context, repo string) (*sftp.Client, sftpAddress, func(), error) {
	addr, err := ParseSFTP(repo)
	if err != nil {
		return nil, addr, nil, err
	}
	args := []string{"-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oUpdateHostKeys=no", "-oClearAllForwardings=yes", "-oPermitLocalCommand=no", "-oConnectTimeout=6", "-oConnectionAttempts=1"}
	if addr.user != "" {
		args = append(args, "-l", addr.user)
	}
	if addr.port != "" {
		args = append(args, "-p", addr.port)
	}
	args = append(append(args, sshAlive...), sshIdentity(repo)...)
	args = append(args, "-s", "--", addr.host, "sftp")
	cmd := exec.CommandContext(ctx, "/usr/bin/ssh", args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/root", "LANG=C"}
	system.Isolate(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, addr, nil, err
	}
	rd, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, addr, nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		rd.Close()
		return nil, addr, nil, err
	}
	client, err := sftp.NewClientPipe(rd, in)
	if err != nil {
		in.Close()
		return nil, addr, nil, Because(locationOffline, errors.Join(err, cmd.Wait()))
	}
	return client, addr, func() { client.Close(); in.Close(); cmd.Wait() }, nil
}

// Use the server's own SFTP filesystem extension.
func sftpUsage(ctx context.Context, repo string, parents int) (CapacityReport, error) {
	var out CapacityReport
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	client, addr, done, err := OpenSFTP(ctx, repo)
	if err != nil {
		return out, CapacityUnavailable
	}
	defer done()
	if _, ok := client.HasExtension("statvfs@openssh.com"); !ok {
		return out, CapacityUnavailable
	}
	for {
		fs, err := client.StatVFS(addr.Dir)
		if err == nil {
			if fs.Bavail > fs.Bfree || fs.Bfree > fs.Blocks {
				return out, CapacityUnavailable
			}
			usage, err := blockUsage(fs.Blocks, fs.Bavail, fs.Frsize)
			if err != nil {
				return out, CapacityUnavailable
			}
			out.Total, out.Available, out.Used = usage.Total, usage.Available, usage.Total-usage.Available
			return out, nil
		}
		// An uninitialised repository or a new profile may not exist yet.
		// Never treat permission or protocol failures as a missing folder.
		if !errors.Is(err, os.ErrNotExist) || parents <= 0 || path.Dir(addr.Dir) == addr.Dir {
			return out, CapacityUnavailable
		}
		parents--
		out.Parent = true
		addr.Dir = path.Dir(addr.Dir)
	}
}
