package service

import (
	"context"
	"os"
	"slices"
	"strings"

	"thebackup/internal/account"
	"thebackup/internal/database"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

func (t *Tenant) recoverPostgres(ctx context.Context, j *job.Job, f *os.File) error {
	a := t.repo.Account
	contents, err := database.PGContents(ctx, a, j, f)
	if err != nil {
		return err
	}
	var limits database.MySQLLimits
	if err := a.UAPI(ctx, "Postgresql", "get_restrictions", nil, &limits); err != nil {
		return database.PostgresUnavailable
	}
	prefix := limits.Prefix
	if prefix == "" {
		prefix = a.Name + "_"
	}
	db := prefix + "tb" + system.Token()[:12]
	if !account.DBPrefix.MatchString(prefix) || !strings.HasPrefix(a.Name, strings.TrimSuffix(prefix, "_")) || len(db) > limits.Database || !plan.PostgresEngine.ValidName(db) {
		return refuse.Denied
	}
	owned := func() (bool, error) {
		rows, err := a.Databases(ctx, plan.PostgresEngine)
		return slices.ContainsFunc(rows, func(d plan.DatabaseInfo) bool { return d.Name == db }), err
	}
	if exists, err := owned(); err != nil || exists {
		return plan.DatabaseUnavailable
	}
	if j.Grant != "" && !t.liveGrant(*j) {
		return refuse.Denied
	}
	if err := a.UAPI(ctx, "Postgresql", "create_database", map[string]string{"name": db}, nil); err != nil {
		return database.CheckDatabaseLimit(ctx, a, "postgresqldatabases", database.PostgresUnavailable)
	}
	j.Result = db
	if err := t.checkpoint(*j); err != nil {
		return err
	}
	if exists, err := owned(); err != nil || !exists {
		return refuse.Denied
	}
	if n, err := database.PGCount(ctx, a, db); err != nil || n != 0 {
		return database.PostgresUnavailable
	}
	if err := database.PGRestore(ctx, a, j, f, db, contents); err != nil {
		return err
	}
	tables, err := database.PGCount(ctx, a, db)
	if err != nil || tables < 1 {
		return database.PostgresImportFailed
	}
	j.Tables = tables
	return nil
}
