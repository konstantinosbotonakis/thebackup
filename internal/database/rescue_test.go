package database

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thebackup/internal/plan"
	"thebackup/internal/testkit"
)

func TestSavedDatabase(t *testing.T) {
	const start = "-- MySQL dump 10.13  Distrib 8.0.46, for Linux (x86_64)\n--\n"
	const end = "\n-- Dump completed on 2026-12-26 21:56:12\n"
	long := strings.Repeat("INSERT INTO `a` VALUES (1);\n", 200)
	dir := t.TempDir()
	testkit.Must(t, os.Mkdir(filepath.Join(dir, "mysql"), 0700))
	for name, c := range map[string]struct {
		file, text string
		want       bool
	}{
		"whole":     {"whole.sql", start + long + end, true},
		"short":     {"short.sql", start + end, true},
		"cut":       {"cut.sql", start + long, false},
		"empty":     {"empty.sql", "", false},
		"unknown":   {"unknown.sql", long, true},
		"packed":    {"packed.sql.gz", "x", true},
		"unmoved":   {"unmoved.sql.68363395183982", start + long + end, false},
		"scheme":    {"scheme.create", start + end, false},
		"roundcube": {"other.sql", start + end, false},
	} {
		testkit.Must(t, os.WriteFile(filepath.Join(dir, "mysql", c.file), []byte(c.text), 0600))
		if got := saved(dir, plan.MySQLEngine, name); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	for rest, want := range map[string]bool{".68363395183982": true, ".1e-05": true, ".gz": false, "": false, ".old": false} {
		if leftover.MatchString(rest) != want {
			t.Errorf("leftover %q", rest)
		}
	}
}
