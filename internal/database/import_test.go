package database

import (
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
)

func TestRefusedImport(t *testing.T) {
	for text, want := range map[string]error{
		"ERROR 1142 (42000) at line 48: CREATE VIEW command denied to user 'alice_t1'@'localhost' for table 'secret'": ImportParts,
		"ERROR 1227 (42000) at line 9: Access denied; you need (at least one of) the SUPER privilege(s)":              ImportParts,
		"ERROR 1273 (HY000) at line 31: Unknown collation: 'utf8mb4_0900_ai_ci'":                                      ImportUnknown,
		"--------------\nINSERT INTO secret\n--------------\n\nERROR 2006 (HY000) at line 39: Server has gone away":   ImportLost,
		"ERROR 1114 (HY000) at line 12: The table 'secret' is full":                                                   ImportFull,
		"ERROR 1064 (42000) at line 3: You have an error in your SQL syntax near 'secret'":                            ImportRefused,
	} {
		err := explainMySQL([]byte(text))
		if !errors.Is(err, want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", text, err)
		}
	}
	if err := explainMySQL([]byte("secret")); strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
	var said lastWords
	for range 3 {
		if n, err := said.Write([]byte(strings.Repeat("x", 5000) + "end")); n != 5003 || err != nil {
			t.Fatal(n, err)
		}
	}
	if len(said.text) != 4096 || !strings.HasSuffix(string(said.text), "end") {
		t.Fatal(len(said.text))
	}
}

// fullDir is a directory on a file system without free space.
func fullDir() string {
	if runtime.GOOS == "linux" {
		return "/proc"
	}
	return "/dev"
}

func TestImportStopsBeforeDiskIsFull(t *testing.T) {
	r := spaceReader{in: strings.NewReader("INSERT"), dir: fullDir()}
	if b, err := io.ReadAll(&r); len(b) != 0 || !errors.Is(err, ImportFull) || !errors.Is(r.err, ImportFull) {
		t.Fatalf("%q %v", b, err)
	}
	r = spaceReader{in: strings.NewReader("INSERT")}
	if b, err := io.ReadAll(&r); string(b) != "INSERT" || err != nil {
		t.Fatalf("%q %v", b, err)
	}
}
