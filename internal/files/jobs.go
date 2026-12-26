package files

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
	"strings"
	"syscall"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

const UndoLifetime = 30 * 24 * time.Hour

type reviewItem struct {
	Path, Action string
	Bytes        int64
}
type Review struct {
	Totals job.FileTotals
	Items  []reviewItem
}

func (p Plan) Review() Review {
	var result Review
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

func Worker(ctx context.Context, r storage.Repository, j job.Job, input io.Reader, data *os.File, out io.Writer) error {
	u, _, err := account.Identify(r.Name)
	if err != nil || u != r.Identity || r.Directory != "" {
		return refuse.Denied
	}
	cmd := exec.CommandContext(ctx, system.Binary, "file-worker", j.Action, j.Result, strconv.FormatBool(j.Overwrite))
	cmd.Dir = u.Home
	cmd.Env = []string{"HOME=" + u.Home}
	cmd.Stdin = input
	if data != nil {
		cmd.ExtraFiles = []*os.File{data}
	}
	cmd.Stdout = out
	cmd.SysProcAttr = system.AccountProcess(&syscall.Credential{Uid: u.UID, Gid: u.GID, Groups: []uint32{}})
	system.Isolate(cmd)
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 4 {
			return Changed
		}
		if exit != nil && exit.ExitCode() == 5 {
			return system.AccountFull
		}
		return errors.New("file recovery worker failed")
	}
	return nil
}

func RunFileWorker(args []string) error {
	if os.Geteuid() == 0 || len(args) != 4 {
		return refuse.Denied
	}
	overwrite, err := strconv.ParseBool(args[3])
	if err != nil {
		return refuse.Invalid
	}
	home, err := os.Open(".")
	if err != nil {
		return err
	}
	defer home.Close()
	fd := int(home.Fd())
	var p Plan
	if err = system.ReadJSON(os.Stdin, &p); err != nil {
		return err
	}
	var data *os.File
	if args[1] != "undoFiles" {
		data = os.NewFile(3, "snapshot")
		if data == nil {
			return refuse.Missing
		}
		defer data.Close()
	}
	switch args[1] {
	case "previewFiles":
		plan, err := PreviewFiles(fd, data, p.Source)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(plan)
	case "applyFiles", "undoFiles":
		return system.FullDisk(ApplyFiles(fd, args[2], p, data, overwrite, args[1] == "undoFiles"))
	default:
		return refuse.Invalid
	}
}

func PrepareFiles(ctx context.Context, r storage.Repository, j *job.Job, node storage.Node, src *os.File) error {
	input, err := json.Marshal(Plan{Source: node})
	if err != nil {
		return err
	}
	// The worker runs as the account. A plan needs about 400 bytes per file.
	out := system.Bounded{Limit: 128 << 20}
	if err = Worker(ctx, r, *j, bytes.NewReader(input), src, &out); out.Full {
		return refuse.TooLarge
	} else if err != nil {
		return err
	}
	var p Plan
	if err = system.ReadJSON(&out, &p); err != nil || p.Source.Path != "/"+j.Path {
		return refuse.Invalid
	}
	for i, item := range p.Items {
		place := "homedir/" + item.Path
		if item.Action == "mkdir" && place == j.Path {
			p.Items[i].Web = node.Web
		}
		if item.Action != "mkdir" || !strings.HasPrefix(j.Path, place+"/") {
			continue
		}
		saved, err := r.Entry(ctx, j.Point, place)
		if err != nil {
			return err
		}
		p.Items[i].After.Mode, p.Items[i].Web = folderMode(saved.Mode), saved.Web
	}
	totals := p.Review().Totals
	j.Totals = &totals
	if err = system.WriteJSON(filepath.Join(r.Work, "plan-"+j.ID), p); err != nil {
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
