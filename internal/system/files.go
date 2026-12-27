package system

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"thebackup/internal/refuse"
)

const (
	Version   = "0.1.4"
	ConfigDir = "/etc/thebackup"
	DataDir   = "/var/lib/thebackup"
	Socket    = "/run/thebackup/panel.sock"
	Binary    = "/usr/local/thebackup/thebackup"
	ResticBin = "/usr/local/thebackup/restic"
)

var (
	Username = regexp.MustCompile(`^[a-z][a-z0-9]{0,15}$`)
	Digest   = regexp.MustCompile("^[0-9a-f]{64}$")
)

func Token() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// Fingerprint deterministic, server-derived review data. Authorization is
// checked separately using the Unix peer and the live account identity.
func ReviewDigest(v any) string {
	data, _ := json.Marshal(v)
	sum := sha256.Sum256(data)
	clear(data)
	return hex.EncodeToString(sum[:])
}

func Private(path string, dir bool) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if st.IsDir() != dir || (!dir && !st.Mode().IsRegular()) || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
		return fmt.Errorf("%s must be private and root-owned", path)
	}
	return nil
}

func ReadJSON(r io.Reader, dst any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return refuse.Invalid
	}
	return nil
}

func WriteJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return WriteFile(path, append(data, '\n'))
}

// WriteFile replaces a private file in one step. After a power cut or on a full
// disk the old content is still there, never a part of the new one.
func WriteFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".state-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return SyncDir(filepath.Dir(path))
}

func ValidRepo(repo string) bool {
	if strings.ContainsAny(repo, "\r\n\x00") {
		return false
	}
	if filepath.IsAbs(repo) {
		return filepath.Clean(repo) == repo && repo != "/"
	}
	return strings.HasPrefix(repo, "sftp:") || strings.HasPrefix(repo, "s3:") || strings.HasPrefix(repo, "b2:") || strings.HasPrefix(repo, "azure:") || strings.HasPrefix(repo, "gs:")
}
