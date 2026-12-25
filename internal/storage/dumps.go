package storage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"

	"thebackup/internal/plan"
	"thebackup/internal/system"
)

func (r Repository) verifyDBSelection(ctx context.Context, id string, s plan.CaptureScope) error {
	for _, e := range plan.DatabaseEngines {
		f := s.DumpSelection(e)
		if f == nil {
			continue
		}
		args := []string{"ls", "--json", "--recursive", id}
		for _, name := range plan.ComponentPaths[string(e)] {
			args = append(args, "/"+name)
		}
		var listing system.Bounded
		if err := r.Run(ctx, r.Work, &listing, args...); err != nil {
			return err
		}
		dec := json.NewDecoder(&listing)
		var paths []string
		for {
			var n Node
			if err := dec.Decode(&n); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return plan.DatabaseDumpMissing
			}
			if n.Type == "" && n.Path == "" {
				continue
			}
			p := strings.TrimPrefix(n.Path, "/")
			if n.Type == "dir" && slices.Contains(e.Roots(), p) {
				continue
			}
			if n.Type != "file" || n.Size <= 0 {
				return plan.DatabaseDumpMissing
			}
			paths = append(paths, p)
		}
		if !f.Matches(paths, e) {
			return plan.DatabaseDumpMissing
		}
	}
	return nil
}
