package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const undoLifetime = 30 * 24 * time.Hour

type fileTotals struct {
	Create, Replace, Folders, Same, Skipped int
}

type reviewItem struct {
	Path, Action string
	Bytes        int64
}
type fileReview struct {
	Totals fileTotals
	Items  []reviewItem
}

func (p filePlan) review() fileReview {
	var result fileReview
	for _, item := range p.Items {
		switch item.Action {
		case "replace":
			result.Totals.Replace++
		case "create":
			result.Totals.Create++
		case "mkdir":
			result.Totals.Folders++
		case "same":
			result.Totals.Same++
		case "skip":
			result.Totals.Skipped++
		}
		result.Items = append(result.Items, reviewItem{item.Path, item.Action, item.After.Bytes})
	}
	return result
}

func (t *Tenant) fileAccess(uid uint32, s State) bool {
	return t.permits(uid, "original", s.OriginalRestore)
}

// A browser may reference a previously reviewed job. All target and
// snapshot fields come from the server's own job history.
func (t *Tenant) fileSource(s State, id string, uid uint32, undo bool, now time.Time) (Job, error) {
	if !digest.MatchString(id) || !t.fileAccess(uid, s) {
		return Job{}, denied
	}
	for _, j := range s.Jobs {
		if j.ID != id {
			continue
		}
		if !t.ownsJob(uid, j) && !(undo && uid == 0) {
			return Job{}, denied
		}
		if undo {
			if j.Action != "applyFiles" || j.Finished.IsZero() || !now.Before(j.Finished.Add(undoLifetime)) {
				break
			}
			if _, err := os.Stat(filepath.Join(t.repo.Work, "undo-"+id)); err != nil {
				break
			}
		} else {
			if j.Action != "previewFiles" || j.State != "Completed" || !now.Before(j.Finished.Add(lifetime)) || !hasPoint(s.Points, j.Point) {
				break
			}
			if _, err := os.Stat(filepath.Join(t.repo.Work, "plan-"+id)); err != nil {
				break
			}
		}
		return j, nil
	}
	return Job{}, missing
}

func (t *Tenant) review(id string, uid uint32) (fileReview, error) {
	if _, err := t.fileSource(t.view(), id, uid, false, time.Now()); err != nil {
		return fileReview{}, err
	}
	f, err := os.Open(filepath.Join(t.repo.Work, "plan-"+id))
	if err != nil {
		return fileReview{}, missing
	}
	defer f.Close()
	var p filePlan
	if err = readJSON(f, &p); err != nil {
		return fileReview{}, err
	}
	return p.review(), nil
}

func (r Repository) fileWorker(ctx context.Context, j Job, input io.Reader, data *os.File, out io.Writer) error {
	u, _, err := identify(r.Name)
	if err != nil || u != r.Identity || r.Directory != "" {
		return denied
	}
	cmd := exec.CommandContext(ctx, binary, "file-worker", j.Action, j.Result, strconv.FormatBool(j.Overwrite))
	cmd.Dir = u.Home
	cmd.Env = []string{"HOME=" + u.Home}
	cmd.Stdin = input
	if data != nil {
		cmd.ExtraFiles = []*os.File{data}
	}
	cmd.Stdout = out
	cmd.SysProcAttr = accountProcess(&syscall.Credential{Uid: u.UID, Gid: u.GID, Groups: []uint32{}})
	isolate(cmd)
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 4 {
			return changed
		}
		return errors.New("file recovery worker failed")
	}
	return nil
}

func runFileWorker(args []string) error {
	if os.Geteuid() == 0 || len(args) != 4 {
		return denied
	}
	overwrite, err := strconv.ParseBool(args[3])
	if err != nil {
		return invalid
	}
	home, err := os.Open(".")
	if err != nil {
		return err
	}
	defer home.Close()
	fd := int(home.Fd())
	var p filePlan
	if err = readJSON(os.Stdin, &p); err != nil {
		return err
	}
	var data *os.File
	if args[1] != "undoFiles" {
		data = os.NewFile(3, "snapshot")
		if data == nil {
			return missing
		}
		defer data.Close()
	}
	switch args[1] {
	case "previewFiles":
		plan, err := previewFiles(fd, data, p.Source)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(plan)
	case "applyFiles", "undoFiles":
		return applyFiles(fd, args[2], p, data, overwrite, args[1] == "undoFiles")
	default:
		return invalid
	}
}

func (r Repository) prepareFiles(ctx context.Context, j *Job, node Node, src *os.File) error {
	input, err := json.Marshal(filePlan{Source: node})
	if err != nil {
		return err
	}
	var out bounded
	if err = r.fileWorker(ctx, *j, bytes.NewReader(input), src, &out); err != nil {
		return err
	}
	var p filePlan
	if err = readJSON(&out, &p); err != nil || p.Source.Path != "/"+j.Path {
		return invalid
	}
	totals := p.review().Totals
	j.Totals = &totals
	if err = writeJSON(filepath.Join(r.Work, "plan-"+j.ID), p); err != nil {
		return err
	}
	now := time.Now()
	if err = os.Chtimes(src.Name(), now, now); err != nil {
		return err
	}
	if err = os.Rename(src.Name(), filepath.Join(r.Work, "payload-"+j.ID)); err != nil {
		os.Remove(filepath.Join(r.Work, "plan-"+j.ID))
		return err
	}
	return nil
}

func (t *Tenant) commitFiles(ctx context.Context, j Job) error {
	r := t.repo
	if !t.fileAccess(j.UID, t.view()) || !digest.MatchString(j.Parent) || !digest.MatchString(j.ID) {
		return denied
	}
	if j.Action == "undoFiles" {
		if j.Result != undoPrefix+j.Parent {
			return invalid
		}
		path := filepath.Join(r.Work, "undo-"+j.Parent)
		manifest, err := os.Open(path)
		if err != nil {
			return missing
		}
		defer manifest.Close()
		if err = r.fileWorker(ctx, j, manifest, nil, nil); err != nil {
			return err
		}
		return os.Remove(path)
	}
	if j.Result != undoPrefix+j.ID {
		return invalid
	}
	pts, err := r.snapshots(ctx)
	if err != nil {
		return err
	}
	if !hasPoint(pts, j.Point) {
		return missing
	}
	data := filepath.Join(r.Work, "payload-"+j.Parent)
	src, err := os.Open(data)
	if err != nil {
		return missing
	}
	defer src.Close()
	preview := filepath.Join(r.Work, "plan-"+j.Parent)
	manifest, err := os.Open(preview)
	if err != nil {
		return missing
	}
	defer manifest.Close()
	// Persist the rollback manifest before the child can exchange any file.
	if err = os.Rename(preview, filepath.Join(r.Work, "undo-"+j.ID)); err != nil {
		return err
	}
	defer os.Remove(data)
	now := time.Now()
	if err = os.Chtimes(filepath.Join(r.Work, "undo-"+j.ID), now, now); err != nil {
		return err
	}
	dir, err := os.Open(r.Work)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = dir.Sync(); err != nil {
		return err
	}
	if j.Grant != "" && !t.liveGrant(j) {
		return denied
	}
	if err = r.fileWorker(ctx, j, manifest, src, nil); err != nil {
		return err
	}
	if j.Totals != nil && j.Totals.Skipped > 0 {
		return omitted
	}
	return nil
}
