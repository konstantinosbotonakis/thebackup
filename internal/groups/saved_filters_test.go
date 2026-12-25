package groups

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"thebackup/internal/plan"
	"thebackup/internal/testkit"
)

// A name that the editor accepts must never stop the next start.
func TestNamesSurviveRestart(t *testing.T) {
	book := Book{Schema: 1}
	all := GroupFilter{Status: "active", All: true}
	var err error
	for _, name := range []string{"İzmir", "izmir", "ΟΔΟΣ", "Straße"} {
		book, err = book.EditFilter(SavedFilter{Name: name, Filter: all}, false, time.Now())
		testkit.Must(t, err)
		book.Jobs, err = ChangeGroup(book.Jobs, GroupJob{Plan: plan.BackupPlan{Name: name, Scope: plan.CaptureScope{Parts: []string{"account"}}}, Filter: all}, false, book.Filters...)
		testkit.Must(t, err)
	}
	for _, name := range []string{"IZMIR", "οδος", "οδοσ"} {
		if _, err = book.EditFilter(SavedFilter{Name: name, Filter: all}, false, time.Now()); err != FilterNameTaken {
			t.Fatalf("%s: %v", name, err)
		}
	}
	raw := filepath.Join(t.TempDir(), groupsFile)
	testkit.Must(t, book.Save(filepath.Dir(raw)))
	data, err := os.ReadFile(raw)
	testkit.Must(t, err)
	loaded, err := ParseGroupBook(data)
	testkit.Must(t, err)
	if len(loaded.Filters) != 4 || len(loaded.Jobs) != 4 {
		t.Fatal("lost a filter or a job", loaded)
	}
	loaded.Filters[0].Name = "Izmir"
	testkit.Must(t, loaded.Save(filepath.Dir(raw)))
	data, err = os.ReadFile(raw)
	testkit.Must(t, err)
	if _, err = ParseGroupBook(data); err == nil {
		t.Fatal("two filters with one name")
	}
}
