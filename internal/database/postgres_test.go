package database

import (
	"strings"
	"testing"

	"thebackup/internal/plan"
)

// The list of an archive that PostgreSQL 10 wrote.
const oldContents = `;
; Dumped from database version: 10.23
;
2960; 1262 16385 DATABASE - alice_shop alice
3; 2615 2200 SCHEMA - public postgres
4; 2615 2201 SCHEMA - public stuff alice
2961; 0 0 COMMENT - SCHEMA public postgres
1; 3079 13076 EXTENSION - plpgsql 
2962; 0 0 COMMENT - EXTENSION plpgsql 
196; 1259 16387 TABLE public stock alice
2963; 0 0 COMMENT public TABLE stock alice
2954; 0 16387 TABLE DATA public stock alice
`

func TestPostgresContents(t *testing.T) {
	wanted := oldContents
	for _, line := range []string{"3; 2615 2200 SCHEMA - public postgres\n", "2961; 0 0 COMMENT - SCHEMA public postgres\n", "2962; 0 0 COMMENT - EXTENSION plpgsql \n"} {
		wanted = strings.Replace(wanted, line, "", 1)
	}
	if got := string(pgBuiltIn.ReplaceAll([]byte(oldContents), nil)); got != wanted {
		t.Fatal(got)
	}
	for text, extension := range map[string]bool{
		`pg_restore: error: could not execute query: ERROR:  permission denied to create extension "postgis"`:                   true,
		`ERROR:  could not open extension control file "/usr/share/pgsql/extension/postgis.control": No such file or directory`: true,
		`ERROR:  extension "postgis" is not available`:                                                                          true,
		`ERROR:  relation "extension" already exists`:                                                                           false,
	} {
		if pgExtension.MatchString(text) != extension {
			t.Error(text)
		}
	}
}

// The internal numbers prove the exchange when nobody can read the content.
func TestLocatePostgres(t *testing.T) {
	p := Pair{plan.PostgresEngine, "alice_shop", "alice_tb000000000000"}
	before := Inspection{Live: dbImage{Identity: "16385", Content: "orders"}, Copy: dbImage{Identity: "16400", Content: "backup"}, Access: "grants"}
	for name, c := range map[string]struct {
		rows                    string
		known, moved, untouched bool
	}{
		"exchanged":        {"alice_tb000000000000|16385 alice_shop|16400", true, true, false},
		"as before":        {"alice_shop|16385 alice_tb000000000000|16400", true, false, true},
		"another database": {"alice_shop|16500 alice_tb000000000000|16400", false, false, false},
		"one is missing":   {"alice_shop|16400", false, false, false},
	} {
		after, err := before.located(p, strings.Fields(c.rows))
		if (err == nil) != c.known {
			t.Errorf("%s: %v", name, err)
		}
		if moved, untouched := p.Exchanged(before, after); err == nil && (moved != c.moved || untouched != c.untouched) {
			t.Errorf("%s: moved=%v untouched=%v", name, moved, untouched)
		}
	}
}
