package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const cronUndoLifetime = 24 * time.Hour

var cronRejected = errors.New("the system did not accept the cron table")

func (t *Tenant) cronAccess(uid uint32, s State) bool {
	return t.permits(uid, "cron", s.CronRecovery)
}

// A root worker must also verify the account generation. Only a current
// account or explicitly authorised reseller may proceed under the account UID.
func (t *Tenant) authorizeCron(ctx context.Context, uid uint32) error {
	if !t.cronAccess(uid, t.view()) {
		return denied
	}
	if uid != 0 {
		if err := t.repo.uapi(ctx, "Features", "has_feature", map[string]string{"name": "cron"}, nil); err != nil {
			return denied
		}
		for _, name := range []string{"cron.allow", "cron.deny"} {
			data, err := os.ReadFile("/etc/" + name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return denied
			}
			listed := false
			for line := range strings.SplitSeq(string(data), "\n") {
				if strings.TrimSpace(line) == t.repo.Name {
					listed = true
					break
				}
			}
			if listed != (name == "cron.allow") {
				return denied
			}
			return t.repo.cronIdentity()
		}
		return denied
	}
	return t.repo.cronIdentity()
}

func (a Account) cronIdentity() error {
	who, _, err := identify(a.Name)
	if err != nil || who != a.Identity || who.UID == 0 {
		return denied
	}
	return nil
}

func (r Repository) savedCron(ctx context.Context, point string) (cronTable, error) {
	// Only the regular table named for this account can supply commands.
	// An absent component is not an instruction to erase a schedule.
	file := "cron/" + r.Name
	node, _, err := r.browse(ctx, point, file)
	if err != nil {
		return cronTable{}, err
	}
	if node.Type != "file" || node.Size < 0 {
		return cronTable{}, missing
	}
	if node.Size > maxCronBytes {
		return cronTable{}, tooLarge
	}
	var raw bounded
	if err = r.run(ctx, r.Work, &raw, "dump", point, "/"+file); err != nil {
		return cronTable{}, err
	}
	if int64(raw.Len()) != node.Size {
		return cronTable{}, badCron
	}
	return cronTable{true, raw.String()}, nil
}

// Use the system's user-table installer, never a shell or the spool files.
// Newer Cronie saves an additional copy in the caller's cache. Confine it
// to the worker's private temporary directory and remove it after the call.
func (r Repository) crontab(ctx context.Context, write *cronTable) (cronTable, error) {
	if err := r.cronIdentity(); err != nil {
		return cronTable{}, err
	}
	dir, err := os.MkdirTemp(r.Work, "cronwork-")
	if err != nil {
		return cronTable{}, err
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
	var output, diagnostic bounded
	cmd.Stdout = &output
	cmd.Stderr = &diagnostic
	isolate(cmd)
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return cronTable{}, ctx.Err()
		}
		var exit *exec.ExitError
		if write == nil && errors.As(err, &exit) && exit.ExitCode() == 1 && output.Len() == 0 && strings.TrimSpace(diagnostic.String()) == "no crontab for "+r.Name {
			return cronTable{}, nil
		}
		return cronTable{}, cronRejected
	}
	if write != nil {
		return cronTable{}, nil
	}
	if output.Len() > maxCronBytes {
		return cronTable{}, tooLarge
	}
	return cronTable{true, output.String()}, nil
}

func (t *Tenant) cronPreview(ctx context.Context, uid uint32, point string) (cronReview, error) {
	pt, ok := findPoint(t.view().Points, point)
	if !ok || !pt.supports("cron") {
		return cronReview{}, denied
	}
	if err := t.authorizeCron(ctx, uid); err != nil {
		return cronReview{}, err
	}
	backup, err := t.repo.savedCron(ctx, point)
	if err != nil {
		return cronReview{}, err
	}
	live, err := t.repo.crontab(ctx, nil)
	if err != nil {
		return cronReview{}, err
	}
	review, err := compareCron(t.repo.ID, point, uid, live, backup)
	if err == nil && uid != 0 {
		login, e := loginShell(t.repo.Name)
		if e != nil {
			return cronReview{}, e
		}
		review.otherShell = !keepsShell(live, backup, login)
	}
	return review, err
}

func loginShell(name string) (string, error) {
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if fields := strings.Split(line, ":"); len(fields) == 7 && fields[0] == name {
			return fields[6], nil
		}
	}
	return "", missing
}

type cronHistory struct {
	Before cronTable
	After  string
}

// Separate each private metadata key from the repository credential.
// Bind ciphertext to this account and restore job to prevent substitution.
func (r Repository) privateCipher(purpose string) (cipher.AEAD, error) {
	master, err := os.ReadFile(r.Key)
	if err != nil {
		return nil, err
	}
	defer clear(master)
	if !digest.Match(bytes.TrimSpace(master)) {
		return nil, invalid
	}
	key, err := hkdf.Key(sha256.New, master, nil, "TheBackup/"+purpose+"/v1/"+r.ID, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (r Repository) saveUndo(purpose, id string, value any) error {
	gcm, err := r.privateCipher(purpose + "-undo")
	if err != nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	defer clear(raw)
	return writeJSON(filepath.Join(r.Work, purpose+"undo-"+id), gcm.Seal(nil, nil, raw, []byte(id)))
}

func (r Repository) loadUndo(purpose, id string, out any) error {
	gcm, err := r.privateCipher(purpose + "-undo")
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(r.Work, purpose+"undo-"+id))
	if err != nil {
		return missing
	}
	defer f.Close()
	var sealed []byte
	if readJSON(f, &sealed) != nil {
		return invalid
	}
	raw, err := gcm.Open(nil, nil, sealed, []byte(id))
	if err != nil {
		return invalid
	}
	defer clear(raw)
	if readJSON(bytes.NewReader(raw), out) != nil {
		return invalid
	}
	return nil
}

func (r Repository) saveCronUndo(id string, before, after cronTable) error {
	return r.saveUndo("cron", id, cronHistory{before, reviewDigest(after)})
}
func (r Repository) loadCronUndo(id string) (cronHistory, error) {
	var h cronHistory
	err := r.loadUndo("cron", id, &h)
	return h, err
}

func (t *Tenant) cronUndo(s State, id string, uid uint32, now time.Time) (Job, error) {
	i := s.jobIndex(id)
	if i < 0 || !digest.MatchString(id) || !t.cronAccess(uid, s) {
		return Job{}, denied
	}
	j := s.Jobs[i]
	if !t.ownsJob(uid, j) || j.Action != "restoreCron" || j.State != "Completed" || !now.Before(j.Finished.Add(cronUndoLifetime)) {
		return Job{}, missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "cronundo-"+id)); err != nil {
		return Job{}, missing
	}
	return j, nil
}

func (t *Tenant) restoreCron(ctx context.Context, j *Job) error {
	r := t.repo
	var next cronTable
	var before string
	var err error
	if j.Action == "undoCron" {
		if _, err = t.cronUndo(t.view(), j.Parent, j.UID, time.Now()); err != nil {
			return err
		}
		history, err := r.loadCronUndo(j.Parent)
		if err != nil {
			return err
		}
		before, next = history.After, history.Before
	} else {
		review, err := t.cronPreview(ctx, j.UID, j.Point)
		if err != nil {
			return err
		}
		next, err = review.selected(j.Cron, j.Overwrite)
		if err != nil {
			return err
		}
		before = reviewDigest(review.Current)
		if err = r.saveCronUndo(j.ID, review.Current, next); err != nil {
			return err
		}
	}
	if err = t.authorizeCron(ctx, j.UID); err != nil {
		return err
	}
	j.Stage = "applyCron"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	// External editors do not participate in our queue. Re-read immediately
	// before installation. Cronie has no compare-and-swap operation.
	live, err := r.crontab(ctx, nil)
	if err != nil {
		return err
	}
	if reviewDigest(live) != before {
		return cronChanged
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	_, writeErr := r.crontab(finish, &next)
	actual, err := r.crontab(finish, nil)
	if err != nil {
		return cronUnverified
	}
	if writeErr != nil && actual == live {
		return writeErr
	}
	if actual != next {
		return cronUnverified
	}
	if j.Action == "undoCron" {
		if err = os.Remove(filepath.Join(r.Work, "cronundo-"+j.Parent)); err != nil {
			return cronUnverified
		}
	}
	return nil
}
