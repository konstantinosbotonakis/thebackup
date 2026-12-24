package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// restic changes snapshot IDs on copy. Only carry annotations across an
// exact original ID match. Never guess from a date or filename.
func (p savedPolicy) remapNotes(points []Point) map[string]Annotation {
	if len(p.Notes) == 0 {
		return nil
	}
	notes := make(map[string]Annotation)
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
			notes[current] = note.mergeProtection(notes[current])
		}
	}
	return notes
}

func verifyRebuild(src, dst []Point) error {
	if len(src) == 0 || len(src) != len(dst) {
		return errors.New("incomplete secondary catalogue")
	}
	type snapshot struct {
		Original, Tree, Group string
		Archive, ArchiveTree  string
		Partial, Account      bool
	}
	key := func(pt Point) snapshot {
		k := snapshot{Original: pt.Original, Tree: pt.Tree, Group: pt.Group, Partial: pt.Partial, Account: pt.Account}
		if pt.Archive != nil {
			k.Archive = pt.Archive.tag()
			k.ArchiveTree = pt.Archive.Tree
		}
		return k
	}
	expected := map[snapshot]int{}
	for _, pt := range src {
		if !digest.MatchString(pt.Original) || !digest.MatchString(pt.Tree) || pt.Archive != nil && (!digest.MatchString(pt.Archive.Snapshot) || !digest.MatchString(pt.Archive.Tree)) {
			return invalid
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
	daemon, err := acquire("serve.lock")
	if err != nil {
		return errors.New("stop the backup service before rebuilding")
	}
	defer daemon.Close()
	config, err := acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer config.Close()
	a, err := loadAccount(name)
	if err != nil {
		return err
	}
	if a.Held == nil || a.Held.Rebuilt {
		return invalid
	}
	if err = private(keyPath(a), false); err != nil {
		return err
	}
	r, err := repository(a)
	if err != nil {
		return err
	}
	var src Repository
	for _, replica := range a.Copies {
		if replica.Label == label {
			src = r.secondary(replica)
			break
		}
	}
	if src.Key == "" {
		return missing
	}
	if err = private(src.Key, false); err != nil {
		return err
	}
	source, err := src.snapshots(ctx)
	if err != nil {
		return err
	}
	if len(source) == 0 {
		return missing
	}
	if err = checkSpace(dataDir, 0); err != nil {
		return err
	}
	base := filepath.Join(dataDir, "repositories")
	if err = os.MkdirAll(base, 0700); err != nil {
		return err
	}
	if err = private(base, true); err != nil {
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
	newID, err := r.initStorage(ctx, true)
	if err != nil {
		return err
	}
	// Check the newly created target against its own identity without
	// altering the held account's original binding until verification.
	r.RepositoryIDs = map[string]string{a.ID: newID}
	if err = r.run(ctx, r.Work, nil, "copy", "--host", a.ID, "--tag", "ready"); err != nil {
		return err
	}
	if err = r.run(ctx, r.Work, nil, "check", "--read-data"); err != nil {
		return err
	}
	if err = r.setEncryption(ctx, !a.Open); err != nil {
		return err
	}
	points, err := r.snapshots(ctx)
	if err != nil {
		return err
	}
	if err = verifyRebuild(source, points); err != nil {
		return err
	}
	if err = syncDir(base); err != nil {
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
	if err = writeJSON(filepath.Join(configDir, name+".json"), a); err != nil {
		return err
	}
	fmt.Println("Verified", len(points), "recovery points in a new local repository. Activation is still on hold.")
	return nil
}
