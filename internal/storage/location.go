package storage

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/system"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// These files sit beside the root-owned "destinations" map. The recovery
// vault carries them, so a replacement host can reach the same storage.
const (
	SFTPKeyFile     = "sftp-key"
	SFTPHostsFile   = "sftp-hosts"
	CredentialsFile = "storage-credentials"
)

var (
	LocationTaken   = refuse.New(http.StatusBadRequest, "A save location with this name already exists. Choose another name.")
	LocationOverlap = refuse.New(http.StatusBadRequest, "This folder is inside another save location, or contains one. Choose a separate folder.")
	locationInvalid = refuse.New(http.StatusBadRequest, "Check the server, user and folder. Folders can contain letters, digits, dots, dashes, underscores and slashes.")
	locationOffline = refuse.New(http.StatusBadRequest, "Could not connect to the server. Check the address and port. After several failed logins, a server can block new attempts for a while.")
	locationHost    = refuse.New(http.StatusBadRequest, "The server identity has changed since you confirmed it. Check the fingerprint with your provider before continuing.")
	locationLogin   = refuse.New(http.StatusBadRequest, "The server refused the login. Check the user and password, or add TheBackup's public key to the server.")
	LocationFolder  = refuse.New(http.StatusBadRequest, "Connected, but TheBackup could not write to this folder. Check the folder and its permissions.")
	LocationBucket  = refuse.New(http.StatusBadRequest, "Could not open the bucket. Check the endpoint, bucket, region and access keys.")
	LocationLocal   = refuse.New(http.StatusBadRequest, "Use a folder owned by root that other users cannot write to, outside system and TheBackup folders.")
)

// Only a server administrator reaches these actions. Show the actual cause
// beside the advice so a refused connection can be diagnosed.
type LocationFailure struct{ advice, cause error }

func (f *LocationFailure) Error() string { return f.advice.Error() + "\n" + f.cause.Error() }
func (f *LocationFailure) Unwrap() error { return f.advice }
func Because(advice, cause error) error {
	if cause == nil || errors.Is(cause, advice) {
		return advice
	}
	return &LocationFailure{advice, cause}
}

var remoteFolder = regexp.MustCompile(`^/?[a-zA-Z0-9._-]+(/[a-zA-Z0-9._-]+)*$`)

type Location struct {
	Name, Type               string
	Path                     string
	Host, User, Folder       string
	Port                     int
	Endpoint, Bucket, Region string
	AccessKey, SecretKey     string
	Password, Fingerprint    string
}
type LocationCheck struct {
	Fingerprint, PublicKey string
	// Provider is set when it publishes this fingerprint for its servers.
	Provider string `json:",omitempty"`
}

// https://docs.hetzner.com/storage/storage-box/general/ (18 Sep 2026)
var storageBoxHosts = []string{
	"SHA256:XqONwb1S0zuj5A1CDxpOSuD2hnAArV1A3wKY7Z3sdgM",
	"SHA256:EMlfI8GsRIfpVkoW1H2u0zYVpFGKkIMKHFZIRkf2ioI",
	"SHA256:oDHZqKXnoMtgvPBjjC57pcuFez28roaEuFcfwyg8O5c",
}

func knownProvider(host, fingerprint string) string {
	if strings.HasSuffix(strings.ToLower(host), ".your-storagebox.de") && slices.Contains(storageBoxHosts, fingerprint) {
		return "Hetzner"
	}
	return ""
}

type ObjectCredentials struct{ AccessKey, SecretKey, Region string }

func (c ObjectCredentials) Env() []string {
	return []string{"AWS_ACCESS_KEY_ID=" + c.AccessKey, "AWS_SECRET_ACCESS_KEY=" + c.SecretKey, "AWS_DEFAULT_REGION=" + c.Region}
}

// Address returns a repository root without credentials.
func (l Location) Address() (string, error) {
	switch l.Type {
	case "local":
		if !filepath.IsAbs(l.Path) || !system.ValidRepo(l.Path) {
			return "", LocationLocal
		}
		return l.Path, nil
	case "sftp":
		if l.Port < 1 || l.Port > 65535 || l.User == "" || !remoteFolder.MatchString(l.Folder) {
			return "", locationInvalid
		}
		u := url.URL{Scheme: "sftp", User: url.User(l.User), Host: net.JoinHostPort(l.Host, strconv.Itoa(l.Port)), Path: "/" + l.Folder}
		if _, err := ParseSFTP(u.String()); err != nil {
			return "", locationInvalid
		}
		return u.String(), nil
	case "s3":
		if strings.ContainsAny(l.AccessKey+l.SecretKey+l.Region, "\r\n\x00") || l.AccessKey == "" || l.SecretKey == "" {
			return "", LocationBucket
		}
		host := strings.TrimSuffix(strings.TrimPrefix(l.Endpoint, "https://"), "/")
		repo := "s3:https://" + host + "/" + l.Bucket
		if l.Folder != "" {
			repo += "/" + l.Folder
		}
		if strings.Contains(host, "/") || l.Folder != "" && !remoteFolder.MatchString(l.Folder) {
			return "", LocationBucket
		}
		if _, _, err := ObjectLocation(repo); err != nil {
			return "", LocationBucket
		}
		return repo, nil
	}
	return "", refuse.Invalid
}

// Administrators need to see where backups go. Never show a password that
// was written into a hand-made address.
func ShownAddress(repo string) string {
	raw, object := strings.CutPrefix(repo, "s3:")
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return repo
	}
	if object {
		return "s3:" + u.Redacted()
	}
	return u.Redacted()
}

// One dedicated key identifies this TheBackup installation. Root's own SSH
// keys and configuration stay untouched.
func sftpSigner(dir string) (ssh.Signer, error) {
	file := filepath.Join(dir, SFTPKeyFile)
	if err := system.Private(file, false); err == nil {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		return ssh.ParsePrivateKey(b)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(key, "thebackup")
	if err != nil {
		return nil, err
	}
	if err = system.WriteFile(file, pem.EncodeToMemory(block)); err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(key)
}

func publicKey(s ssh.Signer) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.PublicKey()))) + " thebackup"
}

// dial never sends a credential before the caller has confirmed the host key.
func (l Location) dial(ctx context.Context, auth ...ssh.AuthMethod) (*ssh.Client, ssh.PublicKey, error) {
	addr := net.JoinHostPort(l.Host, strconv.Itoa(l.Port))
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, Because(locationOffline, err)
	}
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	var host ssh.PublicKey
	config := &ssh.ClientConfig{User: l.User, Auth: auth, HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
		host = key
		if ssh.FingerprintSHA256(key) != l.Fingerprint {
			return locationHost
		}
		return nil
	}}
	c, channels, requests, err := ssh.NewClientConn(conn, addr, config)
	if err != nil {
		conn.Close()
		switch {
		case host == nil:
			return nil, nil, Because(locationOffline, err)
		case ssh.FingerprintSHA256(host) != l.Fingerprint:
			return nil, host, locationHost
		}
		return nil, host, Because(locationLogin, err)
	}
	return ssh.NewClient(c, channels, requests), host, nil
}

func (l Location) Probe(ctx context.Context) (*LocationCheck, error) {
	if l.Port < 1 || l.Port > 65535 || !SSHHost.MatchString(l.Host) && net.ParseIP(l.Host) == nil {
		return nil, locationInvalid
	}
	l.Fingerprint = ""
	_, host, err := l.dial(ctx)
	if host == nil {
		return nil, err
	}
	key, err := sftpSigner(system.ConfigDir)
	if err != nil {
		return nil, err
	}
	print := ssh.FingerprintSHA256(host)
	return &LocationCheck{Fingerprint: print, PublicKey: publicKey(key), Provider: knownProvider(l.Host, print)}, nil
}

// Append the public key over a connection that used the password.
func authorize(conn *ssh.Client, key ssh.Signer) error {
	files, err := sftp.NewClient(conn)
	if err != nil {
		return Because(locationLogin, err)
	}
	defer files.Close()
	if _, err = files.Stat(".ssh"); errors.Is(err, os.ErrNotExist) {
		if err = files.Mkdir(".ssh"); err != nil {
			return Because(locationLogin, err)
		}
		files.Chmod(".ssh", 0700)
	}
	f, err := files.OpenFile(".ssh/authorized_keys", os.O_WRONLY|os.O_CREATE|os.O_APPEND)
	if err != nil {
		return Because(locationLogin, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Because(locationLogin, err)
	}
	if st.Size() == 0 {
		f.Chmod(0600)
	}
	// Seek explicitly. Some servers ignore the append flag.
	if _, err = f.Seek(st.Size(), 0); err != nil {
		return Because(locationLogin, err)
	}
	if _, err = f.Write([]byte("\n" + publicKey(key) + "\n")); err != nil {
		return Because(locationLogin, err)
	}
	return nil
}

// login offers the dedicated key first and the password second, on a single
// connection. Servers can block an address after repeated failed logins.
// The password is never written or logged.
func (l Location) login(ctx context.Context) (*ssh.Client, ssh.PublicKey, error) {
	key, err := sftpSigner(system.ConfigDir)
	if err != nil {
		return nil, nil, err
	}
	methods := []ssh.AuthMethod{ssh.PublicKeys(key)}
	usedPassword := false
	if l.Password != "" {
		methods = append(methods, ssh.PasswordCallback(func() (string, error) {
			usedPassword = true
			return l.Password, nil
		}))
	}
	conn, host, err := l.dial(ctx, methods...)
	if err != nil || !usedPassword {
		return conn, host, err
	}
	err = authorize(conn, key)
	conn.Close()
	if err != nil {
		return nil, nil, err
	}
	return l.dial(ctx, ssh.PublicKeys(key))
}

func (l Location) ConnectSFTP(ctx context.Context) (ssh.PublicKey, error) {
	conn, host, err := l.login(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	files, err := sftp.NewClient(conn)
	if err != nil {
		return nil, Because(LocationFolder, err)
	}
	defer files.Close()
	if err = files.MkdirAll(l.Folder); err != nil {
		return nil, Because(LocationFolder, err)
	}
	test := path.Join(l.Folder, ".thebackup-test-"+system.Token()[:12])
	f, err := files.OpenFile(test, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return nil, Because(LocationFolder, err)
	}
	_, err = f.Write([]byte("test"))
	if err = errors.Join(err, f.Close(), files.Remove(test)); err != nil {
		return nil, Because(LocationFolder, err)
	}
	return host, nil
}

func (l Location) Trust(dir string, host ssh.PublicKey) error {
	name := knownhosts.Normalize(net.JoinHostPort(l.Host, strconv.Itoa(l.Port)))
	line := knownhosts.Line([]string{name}, host)
	file := filepath.Join(dir, SFTPHostsFile)
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// One confirmed key per server. Replace it only through this review.
	kept := []string{}
	for _, entry := range strings.Split(string(old), "\n") {
		if entry != "" && !strings.HasPrefix(entry, name+" ") {
			kept = append(kept, entry)
		}
	}
	return system.WriteFile(file, []byte(strings.Join(append(kept, line), "\n")+"\n"))
}

func Credentials(dir string) (map[string]ObjectCredentials, error) {
	all := map[string]ObjectCredentials{}
	file := filepath.Join(dir, CredentialsFile)
	if err := system.Private(file, false); errors.Is(err, os.ErrNotExist) {
		return all, nil
	} else if err != nil {
		return nil, err
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err = system.ReadJSON(f, &all); err != nil || all == nil {
		return nil, refuse.Invalid
	}
	return all, nil
}

// credentials prefers the account's own environment file. Otherwise it uses
// the keys saved with the location that contains this repository.
func (r Repository) credentials() []string {
	for _, kv := range r.Env {
		if strings.HasPrefix(kv, "AWS_") {
			return r.Env
		}
	}
	repos := []string{r.Repo}
	for _, kv := range r.Env {
		if source, ok := strings.CutPrefix(kv, "RESTIC_FROM_REPOSITORY="); ok {
			repos = append(repos, source)
		}
	}
	for _, repo := range repos {
		if Backend(repo) != "s3" {
			continue
		}
		saved, err := Credentials(system.ConfigDir)
		if err != nil || len(saved) == 0 {
			return r.Env
		}
		roots, err := account.StorageRoots(system.ConfigDir)
		if err != nil {
			return r.Env
		}
		for name, c := range saved {
			if base := strings.TrimSuffix(roots[name], "/"); base != "" && system.Inside(base, repo) {
				return append(c.Env(), r.Env...)
			}
		}
	}
	return r.Env
}

// sshIdentity adds the dedicated key and confirmed hosts to connections that
// use the sftp:// form. Aliases from root's SSH configuration are unchanged.
// The administrator confirmed the key under the name of the server. Its address
// can change, and root may still know that address from another server.
func sshIdentity(repo string) []string {
	if !strings.HasPrefix(repo, "sftp://") {
		return nil
	}
	key := filepath.Join(system.ConfigDir, SFTPKeyFile)
	if system.Private(key, false) != nil {
		return nil
	}
	return []string{"-i", key, "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oCheckHostIP=no", "-oUserKnownHostsFile=" + filepath.Join(system.ConfigDir, SFTPHostsFile) + " /root/.ssh/known_hosts"}
}

// sshAlive ends a connection when the server has not answered for a minute.
// Otherwise a lost route can hold a job, and the queue behind it, for hours.
var sshAlive = []string{"-oServerAliveInterval=20", "-oServerAliveCountMax=3"}

func (r Repository) sshOptions() []string {
	repos := []string{r.Repo}
	for _, kv := range r.Env {
		if source, ok := strings.CutPrefix(kv, "RESTIC_FROM_REPOSITORY="); ok {
			repos = append(repos, source)
		}
	}
	repos = slices.DeleteFunc(repos, func(repo string) bool { return Backend(repo) != "sftp" })
	if len(repos) == 0 {
		return nil
	}
	args := slices.Clone(sshAlive)
	for _, repo := range repos {
		if identity := sshIdentity(repo); identity != nil {
			args = append(args, identity...)
			break
		}
	}
	// restic parses the option as CSV before splitting words, so double quotes
	// are not available here.
	for i, a := range args {
		if strings.Contains(a, " ") {
			args[i] = "'" + a + "'"
		}
	}
	return []string{"-o", "sftp.args=" + strings.Join(args, " ")}
}
