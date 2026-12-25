// Package update installs new versions.
package update

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// releaseSource is where new versions come from. Only the update command
// connects to it, and only when an administrator runs that command.
type releaseSource struct{ api, files string }

var releases = releaseSource{
	api:   "https://api.github.com/repos/konstantinosbotonakis/thebackup/releases/latest",
	files: "https://github.com/konstantinosbotonakis/thebackup/releases/download",
}

const maxRelease = 300 << 20

var environment = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "LANG=C"}

var versionTag = regexp.MustCompile(`^v([0-9]{1,5})\.([0-9]{1,5})\.([0-9]{1,5})$`)

func compareVersions(a, b string) int {
	x, y := versionTag.FindStringSubmatch("v"+a), versionTag.FindStringSubmatch("v"+b)
	for i := 1; i < len(x) && i < len(y); i++ {
		// Up to five digits always fit.
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if order := cmp.Compare(m, n); order != 0 {
			return order
		}
	}
	return 0
}

// GitHub sends downloads to other hosts. They have to stay encrypted.
var client = http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 || via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return errors.New("refused a redirect to " + req.URL.Host)
	}
	return nil
}}

func fetch(ctx context.Context, address string, limit int64, out io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "TheBackup/"+system.Version)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s answered %s", address, resp.Status)
	}
	n, err := io.Copy(out, io.LimitReader(resp.Body, limit+1))
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("the download was cut off. Nothing was changed. Try again")
	}
	if err == nil && n > limit {
		err = fmt.Errorf("%s is larger than expected", address)
	}
	return err
}

func (s releaseSource) latest(ctx context.Context) (string, error) {
	var body strings.Builder
	if err := fetch(ctx, s.api, 1<<20, &body); err != nil {
		return "", err
	}
	var release struct {
		Tag string `json:"tag_name"`
	}
	if err := json.Unmarshal([]byte(body.String()), &release); err != nil {
		return "", err
	}
	if !versionTag.MatchString(release.Tag) {
		return "", errors.New("the newest release has an unexpected name")
	}
	return strings.TrimPrefix(release.Tag, "v"), nil
}

// download stores the package of one version and compares it with its checksum.
func (s releaseSource) download(ctx context.Context, dir, v string) (string, error) {
	const name = "thebackup-linux-amd64.tar.gz"
	address := s.files + "/v" + v + "/" + name
	var sum strings.Builder
	if err := fetch(ctx, address+".sha256", 4096, &sum); err != nil {
		return "", err
	}
	want, _, _ := strings.Cut(sum.String(), " ")
	if !system.Digest.MatchString(want) {
		return "", errors.New("the checksum of the download is unreadable")
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if err = fetch(ctx, address, maxRelease, io.MultiWriter(f, h)); err != nil {
		return "", err
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return "", errors.New("the download does not match its checksum. Nothing was changed")
	}
	return f.Name(), f.Close()
}

// Command hands the newest package to its own installer, which keeps the
// current version and brings it back if the new one does not start.
func Command(ctx context.Context, args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--check" && args[0] != "--now" {
		return refuse.Invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	newest, err := releases.latest(ctx)
	if err != nil {
		return err
	}
	if compareVersions(newest, system.Version) <= 0 {
		fmt.Printf("Version %s is the newest one.\n", system.Version)
		return nil
	}
	fmt.Printf("Version %s is available. You have %s.\n", newest, system.Version)
	if len(args) == 1 && args[0] == "--check" {
		return nil
	}
	lock, err := system.Acquire("update.lock")
	if errors.Is(err, refuse.Busy) {
		return errors.New("another update is running")
	} else if err != nil {
		return err
	}
	defer lock.Close()
	// A lost connection ends this command and leaves its folder behind.
	old, err := filepath.Glob(system.DataDir + "/update-*")
	if err != nil {
		return err
	}
	for _, dir := range old {
		if err = os.RemoveAll(dir); err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp(system.DataDir, "update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file, err := releases.download(ctx, dir, newest)
	if err != nil {
		return err
	}
	unpack := exec.CommandContext(ctx, "tar", "--no-same-owner", "-xzf", file)
	unpack.Dir, unpack.Env, unpack.Stderr = dir, environment, os.Stderr
	if err = unpack.Run(); err != nil {
		return err
	}
	return install(filepath.Join(dir, "thebackup-"+newest, "install.sh"), lock, args)
}

// install lets the installer finish in a session of its own. Neither Ctrl+C nor
// a lost connection reaches it halfway. It keeps the lock when this command
// ends before it does.
func install(script string, lock *os.File, args []string) error {
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Env = environment
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.ExtraFiles = []*os.File{lock}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err := cmd.Run()
	var failure *exec.ExitError
	if errors.As(err, &failure) {
		return errors.New("the update was not installed. The reason is above")
	}
	return err
}
