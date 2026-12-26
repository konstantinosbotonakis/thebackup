package hooks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"

	"golang.org/x/sys/unix"
)

const maxHookBytes = 16 << 20

func Credential() (*syscall.Credential, error) {
	u, err := user.Lookup(hookUser)
	if err != nil || u.Username != hookUser {
		return nil, hookUnavailable
	}
	uid, e1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, e2 := strconv.ParseUint(u.Gid, 10, 32)
	if e1 != nil || e2 != nil || uid == 0 || gid == 0 {
		return nil, hookUnavailable
	}
	owner, err := user.LookupId(u.Uid)
	if err != nil || owner.Username != hookUser {
		return nil, hookUnavailable
	}
	group, err := user.LookupGroupId(u.Gid)
	if err != nil || group.Name != hookUser {
		return nil, hookUnavailable
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: []uint32{}}, nil
}

// Pin every directory component. Neither the panel nor an imported
// configuration can provide an interpreter, a command line or a path.
func openHookDir() (*os.File, error) {
	fd, err := unix.Open("/", unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	for name := range strings.SplitSeq(strings.TrimPrefix(hookDir, "/"), "/") {
		next, e := unix.Openat(fd, name, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if e != nil {
			return nil, e
		}
		fd = next
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			unix.Close(fd)
			return nil, refuse.Denied
		}
	}
	return os.NewFile(uintptr(fd), hookDir), nil
}

func openHook(dir *os.File, name string, gid uint32) (*os.File, string, error) {
	if !hookFilename.MatchString(name) {
		return nil, "", refuse.Invalid
	}
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", hookUnavailable
	}
	f := os.NewFile(uintptr(fd), name)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Nlink != 1 || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&06022 != 0 || st.Size < 1 || st.Size > maxHookBytes || !hookPermissions(&st, gid) || !system.HookFileSafe(fd) {
		f.Close()
		return nil, "", hookUnavailable
	}
	hash := sha256.New()
	if n, e := io.Copy(hash, io.NewSectionReader(f, 0, st.Size)); e != nil || n != st.Size {
		f.Close()
		return nil, "", hookUnavailable
	}
	return f, hex.EncodeToString(hash.Sum(nil)), nil
}

func hookPermissions(st *unix.Stat_t, gid uint32) bool {
	if st.Gid == gid {
		return st.Mode&0050 == 0050
	}
	return st.Mode&0005 == 0005
}

func Programs(gid uint32) map[string]string {
	programs := map[string]string{}
	dir, err := openHookDir()
	if err != nil {
		return programs
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return programs
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		f, sum, err := openHook(dir, entry.Name(), gid)
		if err == nil {
			f.Close()
			programs[entry.Name()] = sum
		}
	}
	return programs
}

type hookPayload struct {
	Event, When, JobID, Action, Status string
	Account, GroupRun                  string                `json:",omitempty"`
	Counts                             *groups.RunCounts     `json:",omitempty"`
	Definition                         *groups.RunDefinition `json:",omitempty"`
	Scheduled                          *bool                 `json:",omitempty"`
	Attempt                            int
	Blocked                            bool      `json:",omitempty"`
	PlanID, PointID                    string    `json:",omitempty"`
	Started, Finished                  time.Time `json:",omitzero"`
	Bytes, Files                       *int64    `json:",omitempty"`
}

func (h Definition) Payload(account string, j job.Job, points []storage.Point) hookPayload {
	p := hookPayload{Event: h.Event, When: h.When, Account: account, JobID: j.ID, Action: j.Action, Attempt: j.Attempt, Status: j.State}
	p.Blocked = slices.ContainsFunc(j.Hooks, func(r job.HookReport) bool {
		return r.Attempt == j.Attempt && r.When == "before" && r.Status != "Completed" && r.Status != "Skipped"
	})
	if h.When == "before" {
		p.Blocked = false
	}
	if slices.Contains(h.Fields, "plan") {
		p.PlanID, p.GroupRun = j.PlanID, j.GroupRun
	}
	if slices.Contains(h.Fields, "timing") {
		p.Started, p.Finished = j.Started.UTC(), j.Finished.UTC()
	}
	if slices.Contains(h.Fields, "point") {
		p.PointID = j.Point
	}
	if j.Clone != nil && slices.Contains(h.Fields, "size") {
		p.Bytes = &j.Clone.Bytes
	}
	for _, point := range points {
		if j.Capture() && point.RunID == j.ID || j.Point != "" && point.ID == j.Point {
			if slices.Contains(h.Fields, "point") {
				p.PointID = point.ID
			}
			if slices.Contains(h.Fields, "size") {
				p.Bytes, p.Files = &point.Bytes, &point.Files
			}
			break
		}
	}
	return p
}

func (h Definition) run(ctx context.Context, r storage.Repository, j job.Job, points []storage.Point) string {
	return h.Program(ctx, h.Payload(r.Name, j, points), func(uid uint32) bool { return uid != r.UID && Identity(r, j) })
}

func (h Definition) Program(ctx context.Context, payload hookPayload, authorized func(uint32) bool) string {
	cred, err := Credential()
	if err != nil || system.ReviewDigest(cred) != h.Runner {
		return "Unavailable"
	}
	dir, err := openHookDir()
	if err != nil {
		return "Unavailable"
	}
	defer dir.Close()
	f, sum, err := openHook(dir, h.Script, cred.Gid)
	if err != nil {
		return "Unavailable"
	}
	defer f.Close()
	if sum != h.SHA256 {
		return "Changed"
	}
	if !authorized(cred.Uid) {
		return "Account changed"
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "Failed"
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(h.Timeout)*time.Second)
	defer cancel()
	// Execute the same open inode that was hashed. The event goes through
	// stdin only. The child's output never enters the panel or service log.
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3")
	cmd.ExtraFiles = []*os.File{f}
	cmd.Dir = "/"
	cmd.Stdin = bytes.NewReader(append(data, '\n'))
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent", "USER=" + hookUser, "LANG=C", "TZ=UTC"}
	cmd.SysProcAttr = system.AccountProcess(cred)
	system.Isolate(cmd)
	if err = cmd.Run(); err == nil {
		return "Completed"
	}
	if ctx.Err() == context.DeadlineExceeded {
		return "Timed out"
	}
	if ctx.Err() != nil {
		return "Cancelled"
	}
	return "Failed"
}
