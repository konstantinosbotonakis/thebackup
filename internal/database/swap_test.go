package database

import (
	"regexp"
	"strings"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/system"
)

// A live website keeps writing. Only what the exchange depends on may count.
func TestLiveDatabaseProof(t *testing.T) {
	image := func(tables, content string) dbImage {
		return dbImage{Names: []string{"cache", "items"}, Identity: tables, Content: content, Bytes: 9, tables: strings.Fields(tables)}
	}
	before := Inspection{Live: image("cache:1 items:2", ""), Copy: image("cache:3 items:4", "backup"), Access: "grants"}
	mysql, postgres := Pair{Engine: plan.MySQLEngine}, Pair{Engine: plan.PostgresEngine}
	busier := before
	busier.Live = image("cache:9 items:2", "")
	if system.ReviewDigest(mysql.Approved(before)) != system.ReviewDigest(mysql.Approved(busier)) || system.ReviewDigest(postgres.Approved(before)) == system.ReviewDigest(postgres.Approved(busier)) {
		t.Fatal("live writes and the review")
	}
	busier.Live.Names = []string{"cache", "items", "new"}
	if system.ReviewDigest(mysql.Approved(before)) == system.ReviewDigest(mysql.Approved(busier)) {
		t.Fatal("a new live table was not reviewed")
	}
	for name, c := range map[string]struct {
		after            Inspection
		moved, untouched bool
	}{
		"moved":                    {Inspection{Live: image("cache:3 items:4", ""), Copy: image("cache:1 items:2", "orders"), Access: "grants"}, true, false},
		"emptied before and after": {Inspection{Live: image("cache:9 items:4", ""), Copy: image("cache:8 items:2", "orders"), Access: "grants"}, true, false},
		"number not visible":       {Inspection{Live: image("items:4", ""), Copy: image("cache:8 items:2", "orders"), Access: "grants"}, true, false},
		"restored tables emptied":  {Inspection{Live: image("cache:9 items:10", ""), Copy: image("cache:8 items:2", "orders"), Access: "grants"}, true, false},
		"nothing happened":         {Inspection{Live: image("cache:9 items:2", ""), Copy: image("cache:3 items:4", "backup"), Access: "grants"}, false, true},
		"copy was edited":          {Inspection{Live: image("cache:1 items:2", ""), Copy: image("cache:3 items:4", "edited"), Access: "grants"}, false, false},
		"one table moved by hand":  {Inspection{Live: image("cache:3 items:2", ""), Copy: image("items:4", "backup"), Access: "grants"}, false, false},
		"no trace of either":       {Inspection{Live: image("cache:9 items:10", ""), Copy: image("cache:11 items:12", "orders"), Access: "grants"}, false, false},
		"access changed":           {Inspection{Live: image("cache:3 items:4", ""), Copy: image("cache:1 items:2", "orders"), Access: "other"}, false, false},
	} {
		if moved, untouched := mysql.Exchanged(before, c.after); moved != c.moved || untouched != c.untouched {
			t.Errorf("%s: moved=%v untouched=%v", name, moved, untouched)
		}
	}
	// Two MyISAM tables made in the same second have the same number.
	twins := Inspection{Live: image("cache:m5 items:m2", ""), Copy: image("cache:m5 items:m4", "backup"), Access: "grants"}
	after := Inspection{Live: twins.Copy, Copy: twins.Live, Access: "grants"}
	if moved, untouched := mysql.Exchanged(twins, after); !moved || untouched {
		t.Fatal("tables of the same second hid the exchange")
	}
	if moved, untouched := mysql.Exchanged(twins, twins); moved || !untouched {
		t.Fatal("tables of the same second looked like an exchange")
	}
	// Undo looks at the previous data. New orders on the website do not matter.
	after = Inspection{Live: image("saved", ""), Copy: image("live", "orders")}
	stamp := mysql.Stamp(after, true)
	after.Live = image("later", "")
	if mysql.Stamp(after, true) != stamp || postgres.Stamp(after, true) == postgres.Stamp(Inspection{Live: image("saved", ""), Copy: after.Copy}, true) {
		t.Fatal("undo stamp")
	}
	after.Copy.Content = "edited"
	if mysql.Stamp(after, true) == stamp {
		t.Fatal("edited previous data accepted")
	}
	guard := mysqlSwitchGuard(account.Account{}, Pair{Live: "alice_live", Copy: "alice_tb000000000000"}, "INNODB_SYS_TABLES")
	if strings.Contains(guard, "PROCESSLIST WHERE DB IN") || !strings.Contains(guard, "PROCESSLIST WHERE DB='alice_tb000000000000'") {
		t.Fatal("connection guard")
	}
	if !strings.Contains(guard, "INNODB_SYS_FOREIGN") || strings.Contains(guard, "KEY_COLUMN_USAGE") {
		t.Fatal("foreign keys")
	}
	// MariaDB skips a table that is being emptied when the same statement reads
	// a grant table. The check then fails although nothing is wrong.
	for _, statement := range strings.Split(guard, ";") {
		if strings.Contains(statement, "mysql.") && strings.Contains(statement, "information_schema.") {
			t.Fatal("one statement reads grants and table details")
		}
	}
}

func TestMySQLRenameOrdering(t *testing.T) {
	pair := Pair{Engine: plan.MySQLEngine, Live: "alice_live", Copy: "alice_tb000000000000"}
	before := Inspection{Live: dbImage{Names: []string{"items", "old"}}, Copy: dbImage{Names: []string{"items", "new"}}}
	long := strings.Repeat("n", 64)
	before.Live.Names = append(before.Live.Names, "zone", "zz"+long[2:])
	statement, err := mysqlRename(pair, before)
	if err != nil {
		t.Fatal(err)
	}
	// After a crash of MySQL the name must still say which table this is.
	for _, step := range []string{"_zone`,", "_zznnnn"} {
		if !strings.Contains(statement, step) {
			t.Fatal("temporary name without", step)
		}
	}
	for _, name := range regexp.MustCompile("`[^`]+`").FindAllString(statement, -1) {
		if len(name) > 66 {
			t.Fatal("name too long for the server", name)
		}
	}
	for _, bad := range []string{"a.b", "x\x60y", "/other", "~", "mysql;x", "\nfoo"} {
		before.Copy.Names[0] = bad
		if _, err := mysqlRename(pair, before); err == nil {
			t.Fatal("unsafe name", bad)
		}
	}
}
func TestDatabaseSwitchVersions(t *testing.T) {
	for version, want := range map[string]string{"5.7.44": "", "8.0.45": "INNODB_TABLES", "10.6.1-MariaDB": "", "10.6.2-MariaDB": "INNODB_SYS_TABLES", "10.11.16-MariaDB": "INNODB_SYS_TABLES", "unknown": ""} {
		catalog, err := mysqlCatalog(version)
		if catalog != want || (err != nil) != (want == "") {
			t.Fatal(version, catalog, err)
		}
	}
}
