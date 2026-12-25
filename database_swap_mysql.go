package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// Native exports go directly into a digest. Neither the dump nor its
// contents go into job state, application logs or temporary SQL files.
type imageWriter struct {
	out io.Writer
	n   int64
}

func (w *imageWriter) Write(b []byte) (int, error) {
	n, err := w.out.Write(b)
	w.n += int64(n)
	return n, err
}
func (im *dbImage) fingerprint(write func(io.Writer) error) error {
	h := sha256.New()
	w := imageWriter{out: h}
	if err := write(&w); err != nil || w.n == 0 {
		return dbSwapUnsupported
	}
	im.Content = hex.EncodeToString(h.Sum(nil))
	im.Bytes = w.n
	return nil
}

// Only the local administrative client handles catalogue queries and the
// fixed exchange. The original SQL import always uses a one-database login.
func mysqlLocal(ctx context.Context, dump string, query string, output io.Writer) error {
	owner, err := user.Lookup("mysql")
	if err != nil || owner.Uid == "0" {
		return dbSwapUnsupported
	}
	socket := ""
	for _, file := range []string{"/var/lib/mysql/mysql.sock", "/run/mysqld/mysqld.sock", "/run/mariadb/mariadb.sock"} {
		st, e := os.Stat(file)
		if e == nil && st.Mode()&os.ModeSocket != 0 && strconv.FormatUint(uint64(st.Sys().(*syscall.Stat_t).Uid), 10) == owner.Uid {
			socket = file
			break
		}
	}
	if socket == "" {
		return dbSwapUnsupported
	}
	defaults := "--no-defaults"
	if e := private("/root/.my.cnf", false); e == nil {
		defaults = "--defaults-file=/root/.my.cnf"
	} else if !errors.Is(e, os.ErrNotExist) {
		return dbSwapUnsupported
	}
	client := "/usr/bin/mysql"
	if _, err = os.Stat("/usr/bin/mariadb"); err == nil {
		client = "/usr/bin/mariadb"
	}
	args := []string{defaults, "--user=root", "--protocol=SOCKET", "--host=localhost", "--socket=" + socket}
	if dump != "" {
		if !mysqlEngine.validName(dump) || query != "" {
			return denied
		}
		if client == "/usr/bin/mysql" {
			client = "/usr/bin/mysqldump"
			args = append(args, "--set-gtid-purged=OFF")
		} else {
			client = "/usr/bin/mariadb-dump"
		}
		args = append(args, "--skip-comments", "--single-transaction", "--quick", "--hex-blob", "--skip-triggers", "--no-tablespaces", "--skip-lock-tables", "--order-by-primary", dump)
	} else {
		args = append(args, "--connect-timeout=5", "--skip-reconnect", "--batch", "--skip-column-names", "--local-infile=0", "--binary-mode")
	}
	cmd := exec.CommandContext(ctx, client, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"LANG=C", "HOME=/nonexistent", "MYSQL_HISTFILE=/dev/null", "MYSQL_TEST_LOGIN_FILE=/nonexistent"}
	if query != "" {
		cmd.Stdin = strings.NewReader(query + "\n")
	}
	cmd.Stdout = output
	isolate(cmd)
	if err = cmd.Run(); err != nil {
		return dbSwapUnsupported
	}
	return nil
}

// Stopping the client does not stop its query. Let the server end it.
const mysqlTimeLimit = `SET @tb=IF(VERSION() LIKE '%MariaDB%','SET SESSION max_statement_time=110','SET SESSION max_execution_time=110000'); PREPARE tb_limit FROM @tb; EXECUTE tb_limit; DEALLOCATE PREPARE tb_limit; `

func mysqlQuery(ctx context.Context, query string) (string, error) {
	var buf bounded
	err := mysqlLocal(ctx, "", mysqlTimeLimit+query, &buf)
	return strings.TrimSuffix(buf.String(), "\n"), err
}

func mysqlCatalog(version string) (string, error) {
	var major, minor, patch int
	if _, err := fmt.Sscanf(version, "%d.%d.%d", &major, &minor, &patch); err != nil {
		return "", dbSwapUnsupported
	}
	if strings.Contains(version, "MariaDB") {
		if major > 10 || major == 10 && (minor > 6 || minor == 6 && patch >= 2) {
			return "INNODB_SYS_TABLES", nil
		}
	} else if major >= 8 {
		return "INNODB_TABLES", nil
	}
	return "", dbSwapUnsupported
}

// The website may keep using the live database. RENAME waits for the queries
// that run on its tables. Nothing else may use the other one.
func mysqlSwitchGuard(a Account, p dbPair) string {
	dbs := "('" + p.Live + "','" + p.Copy + "')"
	return `(SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE DB='` + p.Copy + `' AND ID<>CONNECTION_ID())=0
 AND (SELECT COUNT(*) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA IN ` + dbs + `)=0
 AND (SELECT COUNT(*) FROM information_schema.EVENTS WHERE EVENT_SCHEMA IN ` + dbs + `)=0
 AND (SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA IN ` + dbs + `)=0
 AND (SELECT COUNT(*) FROM information_schema.KEY_COLUMN_USAGE WHERE REFERENCED_TABLE_SCHEMA IS NOT NULL AND (TABLE_SCHEMA IN ` + dbs + ` OR REFERENCED_TABLE_SCHEMA IN ` + dbs + `))=0
 AND (SELECT COUNT(*) FROM mysql.tables_priv WHERE Db IN ` + dbs + `)=0
 AND (SELECT COUNT(*) FROM mysql.columns_priv WHERE Db IN ` + dbs + `)=0
 AND (SELECT COUNT(*) FROM mysql.db WHERE '` + p.Copy + `' LIKE Db AND User<>'` + a.Name + `')=0`
}

// mysqlTables lists both databases with the internal number of every table. A
// table keeps its number when RENAME moves it to another database. A table that
// the website empties gets a new one, and MySQL 8 shows none for a moment, so
// only the staged side must be complete. A partitioned table never has a number.
func mysqlTables(ctx context.Context, p dbPair, catalog string) (live, staged dbImage, err error) {
	rows, err := mysqlQuery(ctx, `SELECT t.TABLE_SCHEMA,HEX(t.TABLE_NAME),`+mysqlMovable+`,i.TABLE_ID FROM information_schema.TABLES t
 LEFT JOIN information_schema.`+catalog+` i ON BINARY i.NAME=BINARY REPLACE(CONCAT(t.TABLE_SCHEMA,'/',t.TABLE_NAME),'-','@002d')
 WHERE t.TABLE_SCHEMA IN ('`+p.Live+`','`+p.Copy+`') ORDER BY BINARY t.TABLE_SCHEMA,BINARY t.TABLE_NAME;`)
	if err != nil {
		return live, staged, err
	}
	images := map[string]*dbImage{p.Live: &live, p.Copy: &staged}
	for _, line := range strings.Split(rows, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 || fields[2] != "1" || images[fields[0]] == nil {
			return live, staged, dbSwapUnsupported
		}
		name, e := hex.DecodeString(fields[1])
		if e != nil || !databaseIdentifier.Match(name) {
			return live, staged, dbSwapUnsupported
		}
		image := images[fields[0]]
		image.Names = append(image.Names, string(name))
		if n, e := strconv.ParseUint(fields[3], 10, 64); e == nil && n > 0 {
			image.tables = append(image.tables, fields[1]+":"+fields[3])
		}
	}
	for _, image := range images {
		if len(image.Names) == 0 || len(image.Names) > 4096 {
			return live, staged, dbSwapUnsupported
		}
	}
	if len(staged.tables) != len(staged.Names) {
		return live, staged, dbSwapUnsupported
	}
	staged.Identity = mysqlDigest(staged.tables)
	return live, staged, nil
}

const mysqlMovable = `COALESCE(t.ENGINE='InnoDB' AND t.CREATE_OPTIONS NOT LIKE '%partitioned%',0)`

func mysqlDigest(list []string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(list, ","))))
}

// inspectMySQL reads the prepared or previous data in full. The live database
// keeps changing, so its content proves nothing. Its size is for the reader.
func inspectMySQL(ctx context.Context, a Account, p dbPair, measure bool) (dbInspection, error) {
	var info dbInspection
	if !username.MatchString(a.Name) || p.Engine != mysqlEngine || !p.valid() {
		return info, denied
	}
	version, err := mysqlQuery(ctx, "SELECT VERSION() WHERE @@lower_case_table_names=0;")
	if err != nil {
		return info, err
	}
	catalog, err := mysqlCatalog(version)
	if err != nil {
		return info, err
	}
	schemas := "('" + p.Live + "','" + p.Copy + "')"
	guard := mysqlSwitchGuard(a, p)
	checks, err := mysqlQuery(ctx, "SELECT ("+guard+"),(SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE DB='"+p.Copy+"' AND ID<>CONNECTION_ID());")
	if err != nil {
		return info, err
	}
	if checks != "1\t0" {
		if strings.HasSuffix(checks, "\t0") {
			return info, dbSwapUnsupported
		}
		return info, dbSwapCopyBusy
	}
	meta, err := mysqlQuery(ctx, `SELECT SCHEMA_NAME,DEFAULT_CHARACTER_SET_NAME,DEFAULT_COLLATION_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME IN `+schemas+` ORDER BY SCHEMA_NAME;
 SELECT * FROM mysql.db WHERE '`+p.Live+`' LIKE Db OR '`+p.Copy+`' LIKE Db ORDER BY Host,Db,User;`)
	if err != nil {
		return info, err
	}
	info.Access = reviewDigest([]string{version, meta})
	if info.Live, info.Copy, err = mysqlTables(ctx, p, catalog); err != nil {
		return info, err
	}
	if err = info.Copy.fingerprint(func(w io.Writer) error { return mysqlLocal(ctx, p.Copy, "", w) }); err != nil {
		return info, err
	}
	if measure {
		// A table can disappear while the website works. The review then
		// leaves the size out.
		size := dbImage{}
		if size.fingerprint(func(w io.Writer) error { return mysqlLocal(ctx, p.Live, "", w) }) == nil {
			info.Live.Bytes = size.Bytes
		}
	}
	return info, nil
}

// Move every current table to a unique temporary name, then move in
// the staged set. One RENAME statement either switches both sets or fails.
func mysqlRename(p dbPair, info dbInspection) (string, error) {
	if !p.valid() || p.Engine != mysqlEngine {
		return "", denied
	}
	for _, names := range [][]string{info.Live.Names, info.Copy.Names} {
		if len(names) < 1 || len(names) > 4096 || !slices.IsSorted(names) {
			return "", dbSwapUnsupported
		}
		for i, name := range names {
			if !databaseIdentifier.MatchString(name) || i > 0 && name == names[i-1] {
				return "", dbSwapUnsupported
			}
		}
	}
	var moves, finish []string
	prefix := "tbswap" + token()[:18]
	table := func(db, name string) string { return "\x60" + db + "\x60.\x60" + name + "\x60" }
	for i, name := range info.Live.Names {
		tmp := table(p.Copy, prefix+strconv.Itoa(i))
		moves = append(moves, table(p.Live, name)+" TO "+tmp)
		finish = append(finish, tmp+" TO "+table(p.Copy, name))
	}
	for _, name := range info.Copy.Names {
		moves = append(moves, table(p.Copy, name)+" TO "+table(p.Live, name))
	}
	return "RENAME TABLE " + strings.Join(append(moves, finish...), ", "), nil
}

const mysqlAttempts = 4

// switchMySQL returns the table set that it moved. A busy website can hold a
// table for longer than the wait, or add a table between the listing and the
// exchange. Both leave everything in place, so try again with a new list.
func switchMySQL(ctx context.Context, a Account, p dbPair, info dbInspection) (dbInspection, error) {
	if !p.valid() || p.Engine != mysqlEngine || !username.MatchString(a.Name) || !digest.MatchString(info.Copy.Identity) {
		return info, denied
	}
	version, err := mysqlQuery(ctx, "SELECT VERSION() WHERE @@lower_case_table_names=0;")
	if err != nil {
		return info, err
	}
	catalog, err := mysqlCatalog(version)
	if err != nil {
		return info, err
	}
	for attempt := range mysqlAttempts {
		if attempt > 0 {
			if !pause(ctx) {
				return info, ctx.Err()
			}
			if e := a.ownsPair(ctx, p); e != nil {
				return info, errors.Join(err, e)
			}
		}
		live, staged, e := mysqlTables(ctx, p, catalog)
		if e != nil {
			return info, errors.Join(err, e)
		}
		// The staged tables are gone, so an earlier attempt did succeed
		// although its answer was lost.
		if staged.Identity != info.Copy.Identity {
			return info, err
		}
		info.Live.Names, info.Live.tables = live.Names, live.tables
		if err = exchangeMySQL(ctx, a, p, info, catalog); err == nil {
			return info, nil
		}
	}
	return info, err
}

func exchangeMySQL(ctx context.Context, a Account, p dbPair, info dbInspection, catalog string) error {
	rename, err := mysqlRename(p, info)
	if err != nil {
		return err
	}
	if !digest.MatchString(info.Copy.Identity) {
		return denied
	}
	names := make([]string, len(info.Live.Names))
	for i, name := range info.Live.Names {
		names[i] = fmt.Sprintf("%X", name)
	}
	// Recheck the live names and the physical InnoDB IDs of the staged tables
	// on the same connection as RENAME. The largest supported list fits in 1 MiB.
	guard := mysqlSwitchGuard(a, p) + fmt.Sprintf(` AND (SELECT COUNT(*)=%[1]d AND SUM(%[2]s)=%[1]d
 AND SHA2(GROUP_CONCAT(HEX(t.TABLE_NAME) ORDER BY BINARY t.TABLE_NAME),256)='%[3]s'
 FROM information_schema.TABLES t WHERE t.TABLE_SCHEMA='%[4]s')`, len(names), mysqlMovable, mysqlDigest(names), p.Live) +
		fmt.Sprintf(` AND (SELECT COUNT(*)=%[1]d AND COUNT(i.TABLE_ID)=%[1]d
 AND SHA2(GROUP_CONCAT(CONCAT(HEX(t.TABLE_NAME),':',i.TABLE_ID) ORDER BY BINARY t.TABLE_NAME),256)='%[2]s'
 FROM information_schema.TABLES t LEFT JOIN information_schema.%[3]s i
 ON BINARY i.NAME=BINARY REPLACE(CONCAT(t.TABLE_SCHEMA,'/',t.TABLE_NAME),'-','@002d')
 WHERE t.TABLE_SCHEMA='%[4]s')`, len(info.Copy.Names), info.Copy.Identity, catalog, p.Copy)
	return mysqlLocal(ctx, "", "SET SESSION lock_wait_timeout=3,group_concat_max_len=1048576; SET @stmt=IF("+guard+",'"+rename+"',NULL); PREPARE tb_switch FROM @stmt; EXECUTE tb_switch;", nil)
}
