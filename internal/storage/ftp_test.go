package storage

import (
	"testing"

	"thebackup/internal/testkit"
)

func TestFTPInventoryTag(t *testing.T) {
	for _, tags := range [][]string{{"account"}, {"directory", "tb-ftp:1"}, {"account", "tb-ftp:1"}} {
		var point Point
		testkit.Must(t, point.ReadTags(tags))
		if point.FTPIndex != (len(tags) == 2 && tags[0] == "account") {
			t.Fatal("incorrect FTP availability")
		}
	}
}
