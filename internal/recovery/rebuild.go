package recovery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// restic changes snapshot IDs on copy. Only carry annotations across an
// exact original ID match. Never guess from a date or filename.
func remapNotes(p account.SavedPolicy, points []storage.Point) map[string]plan.Annotation {
	if len(p.Notes) == 0 {
		return nil
	}
	notes := make(map[string]plan.Annotation)
	byOrigin := make(map[string][]string)
	for _, pt := range points {
		if pt.Original != "" {
			byOrigin[pt.Original] = append(byOrigin[pt.Original], pt.ID)
		}
	}
	for id, note := range p.Notes {
		matches := byOrigin[p.Origins[id]]
		if len(matches) == 0 {
			notes[id] = note
			continue
		}
		for _, current := range matches {
			notes[current] = note.MergeProtection(notes[current])
		}
	}
	return notes
}

func VerifyRebuild(src, dst []storage.Point) error {
	if len(src) == 0 || len(src) != len(dst) {
		return errors.New("incomplete secondary catalogue")
	}
	type snapshot struct {
		Original, Tree, Group string
		Archive, ArchiveTree  string
		Partial, Account      bool
	}
	key := func(pt storage.Point) snapshot {
		k := snapshot{Original: pt.Original, Tree: pt.Tree, Group: pt.Group, Partial: pt.Partial, Account: pt.Account}
		if pt.Archive != nil {
			k.Archive = pt.Archive.Tag()
			k.ArchiveTree = pt.Archive.Tree
		}
		return k
	}
	expected := map[snapshot]int{}
	for _, pt := range src {
		if !system.Digest.MatchString(pt.Original) || !system.Digest.MatchString(pt.Tree) || pt.Archive != nil && (!system.Digest.MatchString(pt.Archive.Snapshot) || !system.Digest.MatchString(pt.Archive.Tree)) {
			return refuse.Invalid
		}
		expected[key(pt)]++
	}
	for _, pt := range dst {
		k := key(pt)
		if expected[k] == 0 {
			return errors.New("recovered snapshot does not match the secondary")
		}
		expected[k]--
	}
	return nil
}

// An explicit offline rebuild creates a new local repository. It never
// writes to the former primary or promotes a replica to a writable master.
func rebuild(ctx context.Context, name, label string) error {
	daemon, err := system.Acquire("serve.lock")
	if err != nil {
		return errors.New("stop the backup service before rebuilding")
	}
	defer daemon.Close()
	config, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer config.Close()
	a, err := account.LoadAccount(name)
	if err != nil {
		return err
	}
	if a.Held == nil || a.Held.Rebuilt {
		return refuse.Invalid
	}
	if err = system.Private(account.KeyPath(a), false); err != nil {
		return err
	}
	r, err := storage.For(a)
	if err != nil {
		return err
	}
	var src storage.Repository
	for _, replica := range a.Copies {
		if replica.Label == label {
			src = r.Secondary(replica)
			break
		}
	}
	if src.Key == "" {
		return refuse.Missing
	}
	if err = system.Private(src.Key, false); err != nil {
		return err
	}
	source, err := src.Snapshots(ctx)
	if err != nil {
		return err
	}
	if len(source) == 0 {
		return refuse.Missing
	}
	if err = system.CheckSpace(system.DataDir, 0); err != nil {
		return err
	}
	base := filepath.Join(system.DataDir, "repositories")
	if err = os.MkdirAll(base, 0700); err != nil {
		return err
	}
	if err = system.Private(base, true); err != nil {
		return err
	}
	dest, err := os.MkdirTemp(base, "rebuilt-"+name+"-")
	if err != nil {
		return err
	}
	incomplete := true
	defer func() {
		if incomplete {
			os.RemoveAll(dest)
		}
	}()
	r.Repo = dest
	r.Env = append(r.Env, "RESTIC_FROM_REPOSITORY="+src.Repo, "RESTIC_FROM_PASSWORD_FILE="+src.Key)
	newID, err := r.InitStorage(ctx, true)
	if err != nil {
		return err
	}
	// Check the newly created target against its own identity without
	// altering the held account's original binding until verification.
	r.RepositoryIDs = map[string]string{a.ID: newID}
	if err = r.Run(ctx, r.Work, nil, "copy", "--host", a.ID, "--tag", "ready"); err != nil {
		return err
	}
	if err = r.Run(ctx, r.Work, nil, "check", "--read-data"); err != nil {
		return err
	}
	if err = r.SetEncryption(ctx, !a.Open); err != nil {
		return err
	}
	points, err := r.Snapshots(ctx)
	if err != nil {
		return err
	}
	if err = VerifyRebuild(source, points); err != nil {
		return err
	}
	if err = system.SyncDir(base); err != nil {
		return err
	}
	// A failed directory sync after publishing the configuration can be
	// ambiguous. Keep the verified data in that case.
	incomplete = false
	a.Repo = dest
	if a.RepositoryIDs == nil {
		a.RepositoryIDs = map[string]string{}
	}
	a.RepositoryIDs[a.ID] = newID
	a.Held.Rebuilt = true
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, name+".json"), a); err != nil {
		return err
	}
	fmt.Println("Verified", len(points), "recovery points in a new local repository. Activation is still on hold.")
	return nil
}
