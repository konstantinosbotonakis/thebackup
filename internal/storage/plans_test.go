package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/testkit"
)

func TestPlanInputValidation(t *testing.T) {
	for _, scope := range []plan.CaptureScope{
		{}, {Parts: []string{"unrecognised"}}, {Parts: []string{"account", "dns"}},
		{Parts: []string{"directory"}}, {Parts: []string{"home"}, Include: []string{"../outside"}},
		{Parts: []string{"home"}, Include: []string{"mail/example.org"}},
		{Parts: []string{"home"}, Exclude: []string{"[bad"}}, {Parts: []string{"home"}, Exclude: []string{"/tmp"}},
		{Parts: []string{"mysql"}, Exclude: []string{"secret"}}, {Parts: []string{"home"}, Include: []string{"*"}},
	} {
		if scope.Valid(false) {
			t.Errorf("accepted scope %+v", scope)
		}
	}
	for _, triggers := range [][]plan.Trigger{{{At: "1:10"}}, {{At: "01:10", Calendar: plan.Calendar{Zone: "Nonsense/Here"}}}, {{At: "12:00"}, {At: "12:00"}}} {
		_, err := plan.ChangePlan(nil, plan.BackupPlan{Name: "test", Scope: plan.CaptureScope{Parts: []string{"home"}}, Times: triggers}, false)
		if err != refuse.Invalid {
			t.Fatal("invalid trigger accepted")
		}
	}
	dir := t.TempDir()
	testkit.Must(t, os.Mkdir(filepath.Join(dir, "homedir"), 0700))
	testkit.Must(t, os.Symlink(t.TempDir(), filepath.Join(dir, "homedir/link")))
	for _, name := range []string{"link", "link/file"} {
		_, err := Sources((plan.CaptureScope{Parts: []string{"home"}, Include: []string{name}}), dir)
		if !errors.Is(err, refuse.Denied) {
			t.Fatalf("symlink traversal accepted: %v", err)
		}
	}
}
