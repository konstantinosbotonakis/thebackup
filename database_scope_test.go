package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDatabaseFilterPolicy(t *testing.T) {
	basic := CaptureScope{Parts: []string{"mysql"}}
	legacy := struct{ Parts, Include, Exclude []string }{basic.Parts, nil, nil}
	basic.ownedDumps = map[databaseEngine]*DatabaseFilter{mysqlEngine: {Mode: "all", selected: []string{"alice_live"}}}
	if reviewDigest(basic) != reviewDigest(legacy) {
		t.Fatal("unfiltered job changed retention identity")
	}
	filter := &DatabaseFilter{Mode: "only", Names: []string{"alice_shop", "alice_blog", "alice_shop"}, MaxMiB: 64}
	for _, bad := range []CaptureScope{
		{Parts: []string{"directory"}, MySQL: filter},
		{Parts: []string{"account"}, MySQL: filter},
		{Parts: []string{"mysql"}, Postgres: filter},
		{Parts: []string{"postgres"}, Postgres: &DatabaseFilter{Mode: "only", Names: []string{"template1"}}},
		{Parts: []string{"mysql"}, MySQL: &DatabaseFilter{Mode: "only"}},
		{Parts: []string{"mysql"}, MySQL: &DatabaseFilter{Mode: "except", Names: []string{"../unsafe"}}},
		{Parts: []string{"mysql"}, MySQL: &DatabaseFilter{Mode: "all", MaxMiB: -1}},
		{Parts: []string{"mysql"}, MySQL: &DatabaseFilter{Mode: "all", Names: []string{"shop"}, MaxMiB: 2}},
		{Parts: []string{"mysql"}, MySQL: &DatabaseFilter{Mode: "other", Names: []string{"shop"}}},
	} {
		if bad.valid(bad.has("directory")) {
			t.Fatalf("invalid scope %+v", bad)
		}
	}
	plan := BackupPlan{Name: "Web", Scope: CaptureScope{Parts: []string{"mysql"}, MySQL: filter}, Times: []Trigger{{At: "00:00"}}}
	s, err := (State{}).changePlan(Request{Plan: &plan}, false)
	must(t, err)
	saved := s.Plans[0]
	if !slices.Equal(saved.Scope.MySQL.Names, []string{"alice_blog", "alice_shop"}) || len(filter.Names) != 3 {
		t.Fatal("noncanonical or mutated selection")
	}
	s.PostgresRecovery = true
	v := portable(s)
	must(t, v.validate(Account{}))
	restored := v.resume(time.Now(), nil, token())
	if !restored.PostgresRecovery || restored.Plans[0].group() != saved.group() {
		t.Fatal("vault changed database policy")
	}
	if _, due := restored.due(time.Now().Add(24 * time.Hour)); !due {
		t.Fatal("schedule lost")
	}
	if v.validate(Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("database policy on directory")
	}
}

func TestDatabaseResolution(t *testing.T) {
	size, large := int64(1<<20), int64(1<<20)+1
	rows := []databaseInfo{{"alice_shop", &size}, {"alice_reports", &large}, {"alice_blog", &size}}
	f := &DatabaseFilter{Mode: "only", Names: []string{"alice_shop", "alice_reports"}, MaxMiB: 1}
	must(t, f.resolve(rows, true))
	if !slices.Equal(f.selected, []string{"alice_shop"}) || f.skipped != 2 {
		t.Fatal("wrong size boundary")
	}
	if err := f.normalized().resolve(rows[:1], false); err != databaseChanged {
		t.Fatal("disappeared selection")
	}
	if err := f.normalized().resolve([]databaseInfo{{"alice_shop", nil}, {"alice_reports", &size}}, true); err != databaseUnavailable {
		t.Fatal("unknown size treated as zero")
	}
	f = &DatabaseFilter{Mode: "except", Names: []string{"alice_reports"}}
	must(t, f.resolve(rows, true))
	if !slices.Equal(f.selected, []string{"alice_blog", "alice_shop"}) {
		t.Fatal("exclusion missed")
	}
	if err := f.normalized().resolve(rows[:1], true); err != databaseChanged {
		t.Fatal("accepted foreign exclusion on save")
	}
	must(t, f.normalized().resolve(rows[:1], false))
	if err := f.normalized().resolve(rows[1:2], false); err != databaseEmpty {
		t.Fatal("empty selection")
	}
	original := BackupPlan{ID: token(), Scope: CaptureScope{Parts: []string{"mysql"}, MySQL: f}}
	next := original
	next.Scope.MySQL = f.normalized()
	must(t, next.Scope.MySQL.resolve(append(rows, databaseInfo{"alice_new", &size}), false))
	if original.group() == next.group() || original.Scope.equalSelection(next.Scope) {
		t.Fatal("new database did not separate expiry")
	}
	raw, err := json.Marshal(next)
	must(t, err)
	if bytes.Contains(raw, []byte("alice_new")) {
		t.Fatal("resolved set leaked into saved policy")
	}
	pt := Point{}
	must(t, pt.readTags([]string{"account", next.tag(), next.Scope.dbTag()}))
	if pt.Group != next.group() || pt.SelectedDatabases != 3 || pt.SkippedDatabases != 1 || !pt.Partial || pt.Account {
		t.Fatal("incorrect snapshot tags")
	}
	if strings.Contains(next.tag(), "alice_") {
		t.Fatal("database name in public tag")
	}
}

func TestDatabaseFileAllowlist(t *testing.T) {
	root := t.TempDir()
	mysql := filepath.Join(root, "mysql")
	pg := filepath.Join(root, "psql")
	must(t, os.Mkdir(mysql, 0700))
	must(t, os.Mkdir(pg, 0700))
	for _, name := range []string{"mysql.sql", "mysql/alice_keep.sql", "mysql/alice_other.sql", "mysql/bob_sibling.sql", "mysql/privileges.json", "psql/psql_grants.sql", "psql/1psql_users.sql"} {
		must(t, os.WriteFile(filepath.Join(root, name), []byte("SELECT 1;\n"), 0600))
	}
	var data bytes.Buffer
	tw := tar.NewWriter(&data)
	must(t, tw.WriteHeader(&tar.Header{Name: "toc.dat", Size: 5, Typeflag: tar.TypeReg}))
	_, err := tw.Write([]byte("PGDMP"))
	must(t, err)
	must(t, tw.WriteHeader(&tar.Header{Name: "123.dat", Size: 2048, Typeflag: tar.TypeReg}))
	_, err = tw.Write(make([]byte, 2048))
	must(t, err)
	must(t, tw.Close())
	must(t, os.WriteFile(filepath.Join(pg, "alice_pg.tar"), data.Bytes(), 0600))
	mysqlRule := &DatabaseFilter{Mode: "only", Names: []string{"alice_keep"}, selected: []string{"alice_keep"}}
	pgRule := &DatabaseFilter{Mode: "only", Names: []string{"alice_pg"}, selected: []string{"alice_pg"}}
	scope := CaptureScope{Parts: []string{"mysql", "postgres"}, MySQL: mysqlRule, Postgres: pgRule}
	files, err := scope.sources(root)
	must(t, err)
	if !slices.Equal(files, []string{"./mysql/alice_keep.sql", "./psql/alice_pg.tar"}) {
		t.Fatal(files)
	}
	if _, err = mysqlRule.normalized().files(root, mysqlEngine); err != databaseEmpty {
		t.Fatal("unresolved filter broadened")
	}
	file := filepath.Join(mysql, "alice_keep.sql")
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	_, err = gz.Write([]byte("SELECT 1;\n"))
	must(t, err)
	must(t, gz.Close())
	must(t, os.WriteFile(file+".gz", compressed.Bytes(), 0600))
	if _, err = scope.sources(root); err != databaseDumpMissing {
		t.Fatal("ambiguous dump accepted")
	}
	must(t, os.Rename(file, file+".original"))
	_, err = scope.sources(root)
	must(t, err)
	must(t, os.WriteFile(file+".gz", compressed.Bytes()[:compressed.Len()-4], 0600))
	if _, err = scope.sources(root); err != databaseDumpMissing {
		t.Fatal("truncated gzip accepted")
	}
	must(t, os.WriteFile(file+".gz", []byte("invalid"), 0600))
	if _, err = scope.sources(root); err != databaseDumpMissing {
		t.Fatal("bad gzip accepted")
	}
	must(t, os.Rename(file+".gz", file+".invalid"))
	must(t, os.Symlink(file+".original", file))
	if _, err = scope.sources(root); err != databaseDumpMissing {
		t.Fatal("linked dump accepted")
	}
	must(t, os.Rename(file, file+".symlink"))
	must(t, os.Link(file+".original", file))
	if _, err = scope.sources(root); err != databaseDumpMissing {
		t.Fatal("hardlink accepted")
	}
	must(t, os.WriteFile(filepath.Join(pg, "alice_pg.tar"), data.Bytes()[:1600], 0600))
	if _, err = pgRule.files(root, postgresEngine); err != databaseDumpMissing {
		t.Fatal("PostgreSQL archive with truncated table data accepted")
	}
	must(t, os.WriteFile(filepath.Join(pg, "alice_pg.tar"), nil, 0600))
	if _, err = pgRule.files(root, postgresEngine); err != databaseDumpMissing {
		t.Fatal("empty archive accepted")
	}
}

func TestSeparatePostgresAccess(t *testing.T) {
	for _, name := range []string{"psql/1psql_users.sql", "psql/psql_grants.sql", "psql/postgres.tar", "psql/template0.tar", "psql/../bob.tar", "psql/unsafe;name.tar", "mysql/foreign.tar", "pgsql/a.tar.gz.gz"} {
		if dumpEngine(name) != "" {
			t.Fatal("unsafe payload", name)
		}
	}
	r := Repository{Account: Account{Identity: Identity{UID: 20}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	pt := Point{ID: token(), Partial: true, Parts: []string{"postgres"}}
	tenant.state = State{Points: []Point{pt}, DatabaseRecovery: true}
	q := Request{Action: "downloadDatabase", Path: "psql/alice_data.tar", ID: pt.ID}
	if len(tenant.visiblePoints(20, tenant.state)) != 0 || tenant.request(q, 20, "Account", time.Now()) != denied {
		t.Fatal("MySQL grant exposed PostgreSQL")
	}
	tenant.state.PostgresRecovery = true
	if len(tenant.visiblePoints(20, tenant.state)) != 1 || len(tenant.visiblePoints(21, tenant.state)) != 0 {
		t.Fatal("visibility mismatch")
	}
	if err = tenant.request(Request{ID: q.ID, Path: "mysql/alice_data.sql", Action: q.Action}, 20, "Account", time.Now()); !errors.Is(err, invalid) {
		t.Fatal("wrong engine")
	}
	if tenant.request(q, 21, "Reseller", time.Now()) != denied {
		t.Fatal("reseller")
	}
	must(t, tenant.request(q, 20, "Account", time.Now()))
}

func TestDatabaseExpiryByActualSelection(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	stage := filepath.Join(root, "stage")
	r := Repository{Account: Account{Identity: Identity{Name: "alice"}, ID: token(), Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	must(t, os.WriteFile(r.Key, []byte(token()), 0600))
	ctx := t.Context()
	must(t, r.run(ctx, root, nil, "init"))
	must(t, os.MkdirAll(filepath.Join(stage, "mysql"), 0700))
	for _, name := range []string{"alice_shop", "alice_logs"} {
		must(t, os.WriteFile(filepath.Join(stage, "mysql", name+".sql"), []byte("SELECT 1;"), 0600))
	}
	plan := BackupPlan{ID: token(), Scope: CaptureScope{Parts: []string{"mysql"}, MySQL: &DatabaseFilter{Mode: "all", MaxMiB: 4}}, Retention: Retention{Last: 2}}
	small, large := int64(4<<20), int64(4<<20)+1
	var runs []string
	for _, size := range []int64{small, large, large, large} {
		capture := plan
		capture.Scope.MySQL = plan.Scope.MySQL.normalized()
		must(t, capture.Scope.MySQL.resolve([]databaseInfo{{"alice_shop", &small}, {"alice_logs", &size}}, true))
		runs = append(runs, token())
		must(t, r.storeRun(ctx, stage, "account", capture, runs[len(runs)-1]))
	}
	// The queue can resume after publication without a resolved in-memory rule.
	if _, err := r.retainRun(ctx, State{}, plan, token()); !errors.Is(err, missing) {
		t.Fatal("unknown run reached expiry", err)
	}
	points, err := r.retainRun(ctx, State{}, plan, runs[3])
	must(t, err)
	if len(points) != 3 || points[0].RunID != runs[3] || points[1].RunID != runs[2] || points[2].RunID != runs[0] || points[2].SelectedDatabases != 2 {
		t.Fatal("previous database selection expired or current selection did not expire")
	}
}

func TestDatabaseProblemDoesNotExposeCommandOutput(t *testing.T) {
	for _, issue := range []error{postgresUnavailable, postgresImportFailed, databaseEmpty, databaseUnavailable, databaseChanged, databaseDumpMissing} {
		if got := problem(Job{}, errors.Join(issue, errors.New("private output"))); got != issue.Error() {
			t.Fatalf("unexpected panel message %q", got)
		}
	}
}
