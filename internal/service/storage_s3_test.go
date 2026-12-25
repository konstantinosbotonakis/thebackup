package service

import (
	"testing"

	"thebackup/internal/system"
)

func TestFoundNames(t *testing.T) {
	for folder, want := range map[string]string{"alice": "alice", "alice-" + system.Token(): "alice", "alice-2": "", "thebackup-old": "", "root": "", "../x": "", "Photos": "", "rebuilt-alice-1": ""} {
		if name, ok := foundName(folder); ok != (want != "") || ok && name != want {
			t.Fatal(folder, name, ok)
		}
	}
}
