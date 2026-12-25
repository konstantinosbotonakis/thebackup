package database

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
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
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
	err := write(&w)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err
	}
	if err != nil || w.n == 0 {
		return SwapUnsupported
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
		return SwapUnsupported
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
		return SwapUnsupported
	}
	defaults := "--no-defaults"
	if e := system.Private("/root/.my.cnf", false); e == nil {
		defaults = "--defaults-file=/root/.my.cnf"
	} else if !errors.Is(e, os.ErrNotExist) {
		return SwapUnsupported
	}
	client := "/usr/bin/mysql"
	if _, err = os.Stat("/usr/bin/mariadb"); err == nil {
		client = "/usr/bin/mariadb"
	}
	args := []string{defaults, "--user=root", "--protocol=SOCKET", "--host=localhost", "--socket=" + socket}
	if dump != "" {
		if !plan.MySQLEngine.ValidName(dump) || query != "" {
			return refuse.Denied
		}
		if client == "/usr/bin/mysql" {
			client = "/usr/bin/mysqldump"
			args = append(args, "--set-gtid-purged=OFF")
		} else {
			client = "/usr/bin/mariadb-dump"
		}
		args = append(args, "--skip-comments", "--single-transaction", "--quick", "--hex-blob", "--skip-triggers", "--no-tablespaces", "--skip-lock-tables", "--order-by-primary", "--max-allowed-packet=1G", dump)
	} else {
		args = append(args, "--connect-timeout=5", "--skip-reconnect", "--batch", "--skip-column-names", "--local-infile=0", "--binary-mode")
	}
	cmd := exec.CommandContext(ctx, client, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"LANG=C", "HOME=/nonexistent", "MYSQL_HISTFILE=/dev/null", "MYSQL_TEST_LOGIN_FILE=/nonexistent"}
	if query != "" {
		cmd.Stdin = strings.NewReader(mysqlSession + query + "\n")
	}
	cmd.Stdout = output
	system.Isolate(cmd)
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return SwapUnsupported
	}
	return nil
}

// The server can have other defaults. With NO_BACKSLASH_ESCAPES the patterns in
// the grant tables match nothing, and without autocommit every check would go on
// holding what it read.
const mysqlSession = "SET SESSION sql_mode='',autocommit=1; "

// Stopping the client does not stop its query. Let the server end it.
const mysqlTimeLimit = `SET @tb=IF(VERSION() LIKE '%MariaDB%','SET SESSION max_statement_time=110','SET SESSION max_execution_time=110000'); PREPARE tb_limit FROM @tb; EXECUTE tb_limit; DEALLOCATE PREPARE tb_limit; `

func mysqlQuery(ctx context.Context, query string) (string, error) {
	var buf system.Bounded
	err := mysqlLocal(ctx, "", mysqlTimeLimit+query, &buf)
	return strings.TrimSuffix(buf.String(), "\n"), err
}

func mysqlCatalog(version string) (string, error) {
	var major, minor, patch int
	if _, err := fmt.Sscanf(version, "%d.%d.%d", &major, &minor, &patch); err != nil {
		return "", SwapUnsupported
	}
	if strings.Contains(version, "MariaDB") {
		if major > 10 || major == 10 && (minor > 6 || minor == 6 && patch >= 2) {
			return "INNODB_SYS_TABLES", nil
		}
	} else if major >= 8 {
		return "INNODB_TABLES", nil
	}
	return "", SwapUnsupported
}

// mysqlSwitchGuard sets @tb_access and @tb_plain. The website may keep using the
// live database. RENAME waits for the queries that run on its tables. Nothing
// else may use the other one.
//
// Every statement reads either the grant tables or information_schema. MariaDB
// passes over a table that somebody empties at that moment when the statement
// already reads a grant table. Otherwise it waits for the answer.
func mysqlSwitchGuard(a account.Account, p Pair) string {
	dbs := "('" + p.Live + "','" + p.Copy + "')"
	return `SET @tb_access=(SELECT COUNT(*) FROM mysql.tables_priv WHERE Db IN ` + dbs + `)=0
 AND (SELECT COUNT(*) FROM mysql.columns_priv WHERE Db IN ` + dbs + `)=0
 AND (SELECT COUNT(*) FROM mysql.db WHERE '` + p.Copy + `' LIKE Db AND User<>'` + a.Name + `')=0;
SET @tb_plain=(SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE DB='` + p.Copy + `' AND ID<>CONNECTION_ID())=0
 AND (SELECT COUNT(*) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA IN ` + dbs + `)=0
 AND (SELECT COUNT(*) FROM information_schema.EVENTS WHERE EVENT_SCHEMA IN ` + dbs + `)=0
 AND (SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA IN ` + dbs + `)=0
 AND (SELECT COUNT(*) FROM information_schema.KEY_COLUMN_USAGE WHERE REFERENCED_TABLE_SCHEMA IS NOT NULL AND (TABLE_SCHEMA IN ` + dbs + ` OR REFERENCED_TABLE_SCHEMA IN ` + dbs + `))=0;
`
}

// mysqlTables lists both databases with the internal number of every table. A
// table keeps its number when RENAME moves it to another database. A table that
// the website empties gets a new one, and MySQL 8 shows none for a moment, so
// only the staged side must be complete. A partitioned table never has a number.
func mysqlTables(ctx context.Context, p Pair, catalog string) (live, staged dbImage, err error) {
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
			return live, staged, SwapUnsupported
		}
		name, e := hex.DecodeString(fields[1])
		if e != nil || !plan.DatabaseIdentifier.Match(name) {
			return live, staged, SwapUnsupported
		}
		image := images[fields[0]]
		image.Names = append(image.Names, string(name))
		if n, e := strconv.ParseUint(fields[3], 10, 64); e == nil && n > 0 {
			image.tables = append(image.tables, fields[1]+":"+fields[3])
		}
	}
	for _, image := range images {
		if len(image.Names) == 0 || len(image.Names) > 4096 {
			return live, staged, SwapUnsupported
		}
	}
	if len(staged.tables) != len(staged.Names) {
		return live, staged, SwapUnsupported
	}
	staged.Identity = mysqlDigest(staged.tables)
	return live, staged, nil
}

const mysqlMovable = `COALESCE(t.ENGINE='InnoDB' AND t.CREATE_OPTIONS NOT LIKE '%partitioned%',0)`

func mysqlDigest(list []string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(list, ","))))
}

// How long a review may read, while a person waits for the answer.
const (
	reviewCopy = 30 * time.Second
	reviewLive = 10 * time.Second
)

// InspectMySQL reads the prepared or previous data in full. The live database
// keeps changing, so its content proves nothing. Its size is for the reader.
//
// A review only gets a moment for both. It has no content when that was too
// short. The job reads the data in full before it changes anything.
func InspectMySQL(ctx context.Context, a account.Account, p Pair, review bool) (Inspection, error) {
	var info Inspection
	if !system.Username.MatchString(a.Name) || p.Engine != plan.MySQLEngine || !p.Valid() {
		return info, refuse.Denied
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
	checks, err := mysqlQuery(ctx, mysqlSwitchGuard(a, p)+"SELECT @tb_access AND @tb_plain,(SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE DB='"+p.Copy+"' AND ID<>CONNECTION_ID());")
	if err != nil {
		return info, err
	}
	if checks != "1\t0" {
		if strings.HasSuffix(checks, "\t0") {
			return info, SwapUnsupported
		}
		return info, SwapCopyBusy
	}
	meta, err := mysqlQuery(ctx, `SELECT SCHEMA_NAME,DEFAULT_CHARACTER_SET_NAME,DEFAULT_COLLATION_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME IN `+schemas+` ORDER BY SCHEMA_NAME;
 SELECT * FROM mysql.db WHERE '`+p.Live+`' LIKE Db OR '`+p.Copy+`' LIKE Db ORDER BY Host,Db,User;`)
	if err != nil {
		return info, err
	}
	info.Access = system.ReviewDigest([]string{version, meta})
	if info.Live, info.Copy, err = mysqlTables(ctx, p, catalog); err != nil {
		return info, err
	}
	read := func(im *dbImage, db string, limit time.Duration) error {
		ctx := ctx
		if review {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, limit)
			defer cancel()
		}
		return im.fingerprint(func(w io.Writer) error { return mysqlLocal(ctx, db, "", w) })
	}
	if err = read(&info.Copy, p.Copy, reviewCopy); err != nil && !(review && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded)) {
		return info, err
	}
	if review {
		// A table can disappear while the website works. The review then
		// leaves the size out.
		var size dbImage
		if read(&size, p.Live, reviewLive) == nil {
			info.Live.Bytes = size.Bytes
		}
	}
	return info, nil
}

// Move every current table to a unique temporary name, then move in
// the staged set. One RENAME statement either switches both sets or fails.
func mysqlRename(p Pair, info Inspection) (string, error) {
	if !p.Valid() || p.Engine != plan.MySQLEngine {
		return "", refuse.Denied
	}
	for _, names := range [][]string{info.Live.Names, info.Copy.Names} {
		if len(names) < 1 || len(names) > 4096 || !slices.IsSorted(names) {
			return "", SwapUnsupported
		}
		for i, name := range names {
			if !plan.DatabaseIdentifier.MatchString(name) || i > 0 && name == names[i-1] {
				return "", SwapUnsupported
			}
		}
	}
	var moves, finish []string
	prefix := "tbswap" + system.Token()[:18]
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

// Every RENAME can hold up the website for three seconds, so there are only four.
// Waiting for a good moment costs the website nothing. When the patience is over,
// one last RENAME finds out whether the long query is in the way at all.
const (
	mysqlRenames  = 4
	mysqlPatience = 30 * time.Second
)

// SwitchMySQL returns the table set that it moved. A busy website can hold a
// table for longer than the wait, or add a table between the listing and the
// exchange. Both leave everything in place, so try again with a new list.
func SwitchMySQL(ctx context.Context, a account.Account, p Pair, info Inspection) (Inspection, error) {
	if !p.Valid() || p.Engine != plan.MySQLEngine || !system.Username.MatchString(a.Name) || !system.Digest.MatchString(info.Copy.Identity) {
		return info, refuse.Denied
	}
	version, err := mysqlQuery(ctx, "SELECT VERSION() WHERE @@lower_case_table_names=0;")
	if err != nil {
		return info, err
	}
	catalog, err := mysqlCatalog(version)
	if err != nil {
		return info, err
	}
	start, renames := time.Now(), 0
	for {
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
		patient := time.Since(start) < mysqlPatience
		var renamed bool
		if renamed, err = exchangeMySQL(ctx, a, p, info, catalog, patient); err == nil {
			return info, nil
		}
		if renamed {
			renames++
		}
		if renames == mysqlRenames || !patient {
			return info, err
		}
		if !system.Pause(ctx) {
			return info, ctx.Err()
		}
		if e := OwnsPair(ctx, a, p); e != nil {
			return info, errors.Join(err, e)
		}
	}
}

// exchangeMySQL tells whether the checks passed, so that RENAME did run. With
// patient it leaves the website alone while a long query would block RENAME.
func exchangeMySQL(ctx context.Context, a account.Account, p Pair, info Inspection, catalog string, patient bool) (renamed bool, err error) {
	rename, err := mysqlRename(p, info)
	if err != nil {
		return false, err
	}
	if !system.Digest.MatchString(info.Copy.Identity) {
		return false, refuse.Denied
	}
	names := make([]string, len(info.Live.Names))
	for i, name := range info.Live.Names {
		names[i] = fmt.Sprintf("%X", name)
	}
	quiet := "1"
	if patient {
		quiet = `(SELECT COUNT(*) FROM information_schema.INNODB_TRX x JOIN information_schema.PROCESSLIST l ON l.ID=x.trx_mysql_thread_id
 WHERE l.DB='` + p.Live + `' AND l.TIME>=3)=0`
	}
	// Recheck the live names and the physical InnoDB IDs of the staged tables
	// on the same connection as RENAME. The largest supported list fits in 1 MiB.
	query := "SET SESSION lock_wait_timeout=3,group_concat_max_len=1048576;\n" + mysqlSwitchGuard(a, p) +
		fmt.Sprintf(`SET @tb_staged=(SELECT COUNT(*)=%[1]d AND COUNT(i.TABLE_ID)=%[1]d
 AND SHA2(GROUP_CONCAT(CONCAT(HEX(t.TABLE_NAME),':',i.TABLE_ID) ORDER BY BINARY t.TABLE_NAME),256)='%[2]s'
 FROM information_schema.TABLES t LEFT JOIN information_schema.%[3]s i
 ON BINARY i.NAME=BINARY REPLACE(CONCAT(t.TABLE_SCHEMA,'/',t.TABLE_NAME),'-','@002d')
 WHERE t.TABLE_SCHEMA='%[4]s');
`, len(info.Copy.Names), info.Copy.Identity, catalog, p.Copy) +
		"SET @tb_quiet=" + quiet + ";\n" +
		fmt.Sprintf(`SET @tb_live=(SELECT COUNT(*)=%[1]d AND SUM(%[2]s)=%[1]d
 AND SHA2(GROUP_CONCAT(HEX(t.TABLE_NAME) ORDER BY BINARY t.TABLE_NAME),256)='%[3]s'
 FROM information_schema.TABLES t WHERE t.TABLE_SCHEMA='%[4]s');
`, len(names), mysqlMovable, mysqlDigest(names), p.Live) +
		"SET @tb_stmt=IF(@tb_access AND @tb_plain AND @tb_staged AND @tb_quiet AND @tb_live,'" + rename + "',NULL);\n" +
		"PREPARE tb_switch FROM @tb_stmt; SELECT 'rename'; EXECUTE tb_switch;"
	var out system.Bounded
	err = mysqlLocal(ctx, "", query, &out)
	return out.Len() > 0, err
}
