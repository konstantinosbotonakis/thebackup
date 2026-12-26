package clone

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// A successful handoff binds exactly one local account generation to one
// source. Independent of the archive cache, this receipt survives restarts.
type cloneReceipt struct {
	Origin, Receiver, Source, Domain, Owner, Run string
	Target                                       account.Identity
	Pending, Staging                             bool
	Checked                                      time.Time
}

func cloneReceiptPath(name string) string {
	return filepath.Join(system.DataDir, "clones", name, "receipt")
}

func (r cloneReceipt) allows(origin string, q Request) bool {
	return r.Origin == origin && r.Receiver == q.Receiver && r.Source == q.Source && r.Domain == q.Domain && !r.Pending && (r.Run == "" || r.Run != q.Run) && (r.Target.Name == "" || q.Refresh && r.Target.Name == q.Account)
}

// rebind starts over as long as nothing was created here. An attempt that ended
// on the way must not tie the account to its owner, domain or server of that day.
func (r *cloneReceipt) rebind(origin string, q Request) {
	if r.Target.Name == "" && !r.Pending {
		r.Origin, r.Receiver, r.Source, r.Domain = origin, q.Receiver, q.Source, q.Domain
	}
}

// cPanel may already route this primary domain to a different account,
// even when the requested Unix username is free.
func cloneDomainMatches(domain, account string) bool {
	f, err := os.Open("/etc/userdomains")
	if err != nil {
		return false
	}
	defer f.Close()
	found := false
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		name, owner, ok := strings.Cut(scan.Text(), ":")
		if strings.EqualFold(strings.TrimSpace(name), domain) {
			if !ok || account == "" || strings.TrimSpace(owner) != account {
				return false
			}
			found = true
		}
	}
	return scan.Err() == nil && (account == "" || found)
}

func (r cloneReceipt) ready(q Request) bool {
	if !cloneDomainMatches(q.Domain, r.Target.Name) {
		return false
	}
	if _, err := os.Lstat(filepath.Join(system.ConfigDir, q.Account+".json")); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	if q.Owner != "" && q.Owner != "root" {
		if _, _, err := account.InspectAccount(q.Owner); err != nil || q.Owner == q.Account {
			return false
		}
	}
	if r.Target.Name == "" {
		a := account.Account{Identity: account.Identity{Name: q.Account, UID: 1, Home: "/home/" + q.Account}}
		return a.Vacant() == nil
	}
	who, details, err := account.Metadata(q.Account)
	return err == nil && who == r.Target && details.Owner == r.Owner && details.Domain == r.Domain && (!details.Suspended || q.Suspend)
}

func receiveClone(ctx context.Context, origin, protocol string, w Wire) error {
	p, err := permitFor(origin)
	if err != nil {
		return refuse.Denied
	}
	if err = w.Send(Hello{protocol, p.Receiver, p.Refresh}); err != nil {
		return err
	}
	var q Request
	if w.Receive(&q) != nil {
		return refuse.Invalid
	}
	if q == (Request{}) {
		return nil
	}
	reply := func(state string) error { return w.Send(Reply{state, q.Run}) }
	if !p.accepts(q) {
		return reply("refused")
	}
	lock, err := system.Acquire("clone-" + q.Account + ".lock")
	if err != nil {
		return reply("refused")
	}
	defer lock.Close()
	receipt := cloneReceiptPath(q.Account)
	dir := filepath.Dir(receipt)
	if cloneDir(filepath.Dir(dir)) != nil || cloneDir(dir) != nil {
		return reply("refused")
	}
	var r cloneReceipt
	if err = system.ReadPrivateJSON(receipt, &r); errors.Is(err, os.ErrNotExist) {
		r = cloneReceipt{Origin: origin, Receiver: q.Receiver, Source: q.Source, Domain: q.Domain}
		if !r.ready(q) || system.WriteJSON(receipt, r) != nil {
			return reply("refused")
		}
	} else if err != nil {
		return reply("refused")
	}
	r.rebind(origin, q)
	if !r.allows(origin, q) || !r.ready(q) {
		return reply("refused")
	}
	file := filepath.Join(dir, "cpmove-"+q.Account+".tar")
	// Only clear a prior stage that our own receipt marked as disposable.
	// A pending restore may still be reading it and was refused above.
	if r.Staging {
		if releaseClonePackage(file) != nil {
			return reply("refused")
		}
	} else if _, err = os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		return reply("refused")
	}
	if err = reply("accepted"); err != nil {
		return err
	}
	var m cloneManifest
	if w.Receive(&m) != nil || !m.valid() {
		return refuse.Invalid
	}
	cache, err := receivePackage(ctx, w, dir, m, q)
	if err != nil {
		if errors.Is(err, refuse.LowSpace) {
			return reply("space")
		}
		return reply("invalid")
	}
	defer cache.Close()
	// Transfers may overlap, but only one restorepkg can run at a time.
	// Keep the source cancellable while waiting for the destination.
	handoff, err := waitCloneHandoff(ctx)
	if err != nil {
		return reply("refused")
	}
	defer handoff.Close()
	r.Staging = true
	if system.WriteJSON(receipt, r) != nil {
		return reply("refused")
	}
	defer func() {
		if r.Staging && !r.Pending {
			releaseClonePackage(file)
		}
	}()
	if err = cache.stage(ctx, file, m, q); err != nil {
		return reply("invalid")
	}
	if err = reply("verified"); err != nil {
		return err
	}
	// Every account restore on this server waits for the lock held here.
	applied := make(chan error, 1)
	go func() { applied <- w.Expect(q.Run, "apply") }()
	select {
	case err = <-applied:
	case <-time.After(cloneApplyLimit):
		err = errors.New("the source did not confirm the transfer in time")
	}
	if err != nil {
		return err
	}
	fresh, err := permitFor(origin)
	if err != nil || !fresh.accepts(q) || !r.ready(q) || ctx.Err() != nil {
		return reply("refused")
	}
	r.Pending, r.Run, r.Checked = true, q.Run, time.Time{}
	if system.WriteJSON(receipt, r) != nil {
		return reply("refused")
	}
	refresh := r.Target.Name != ""
	if err = r.apply(ctx, q, file); err != nil {
		return reply("pending")
	}
	if releaseClonePackage(file) != nil {
		return reply("pending")
	}
	r.Pending, r.Staging, r.Checked = false, false, time.Now().UTC()
	if system.WriteJSON(receipt, r) != nil {
		return reply("pending")
	}
	if refresh {
		return reply("refreshed")
	}
	return reply("created")
}

var cloneApplyLimit = 5 * time.Minute

func waitCloneHandoff(ctx context.Context) (*os.File, error) {
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		lock, err := system.Acquire("restorepkg.lock")
		if err != refuse.Busy {
			return lock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func receivePackage(ctx context.Context, w Wire, dir string, m cloneManifest, q Request) (*cloneCache, error) {
	file := filepath.Join(dir, "blocks")
	if err := system.Private(file, false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, refuse.Denied
	}
	aead, err := cacheCipher(clonePeersDir+"/key-"+q.Account, cloneBlocks(m.Bytes))
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	cache := newCloneCache(f, aead, q)
	complete := false
	defer func() {
		if !complete {
			f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	encrypted := m.Bytes + cloneBlocks(m.Bytes)*int64(aead.Overhead())
	if err = system.CheckSpace(file, max(0, encrypted-info.Size())+2*m.Bytes); err != nil {
		return nil, err
	}
	if err = w.Send(Reply{"ready", q.Run}); err != nil {
		return nil, err
	}
	if err = w.receiveBlocks(ctx, cache, m); err != nil {
		return nil, err
	}
	if err = system.CheckSpace(file, 2*m.Bytes); err != nil {
		return nil, err
	}
	complete = true
	return cache, nil
}

func (r *cloneReceipt) apply(ctx context.Context, q Request, file string) error {
	args := []string{"--restricted"}
	if r.Target.Name != "" {
		args = append(args, "--skipaccount")
	}
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/scripts/restorepkg", append(args, file)...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	system.Isolate(cmd)
	if cmd.Run() != nil {
		return Unconfirmed
	}
	who, d, err := account.Metadata(q.Account)
	if err != nil || who.Name != q.Account || d.Domain != q.Domain || r.Target.Name != "" && who != r.Target {
		return Unconfirmed
	}
	r.Target = who
	check := func(fn string, args ...string) error {
		now, details, err := account.Metadata(q.Account)
		if err != nil || now != who || details.Domain != q.Domain {
			return Unconfirmed
		}
		cmd := exec.CommandContext(ctx, "/usr/local/cpanel/bin/whmapi1", append([]string{"--output=json", fn, "user=" + q.Account}, args...)...)
		cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
		system.Isolate(cmd)
		var buf system.Bounded
		cmd.Stdout = &buf
		var res struct{ Metadata struct{ Result int } }
		if cmd.Run() != nil || json.Unmarshal(buf.Bytes(), &res) != nil || res.Metadata.Result != 1 {
			return Unconfirmed
		}
		return nil
	}
	if q.Suspend && !d.Suspended && check("suspendacct", "reason=TheBackup clone", "disallowun=1") != nil {
		return Unconfirmed
	}
	if q.Owner != "" && q.Owner != d.Owner && check("modifyacct", "owner="+q.Owner) != nil {
		return Unconfirmed
	}
	if q.Package != "" && q.Package != d.Package && check("changepackage", "pkg="+q.Package) != nil {
		return Unconfirmed
	}
	now, details, err := account.Metadata(q.Account)
	if err != nil || now != who || details.Domain != q.Domain || !cloneDomainMatches(q.Domain, q.Account) || q.Suspend && !details.Suspended || q.Owner != "" && q.Owner != details.Owner || q.Package != "" && q.Package != details.Package {
		return Unconfirmed
	}
	r.Owner = details.Owner
	return nil
}
