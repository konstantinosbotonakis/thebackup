package main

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

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// These files sit beside the root-owned "destinations" map. The recovery
// vault carries them, so a replacement host can reach the same storage.
const (
	sftpKeyFile     = "sftp-key"
	sftpHostsFile   = "sftp-hosts"
	credentialsFile = "storage-credentials"
)

var (
	locationTaken   = refuse(http.StatusBadRequest, "A save location with this name already exists. Choose another name.")
	locationOverlap = refuse(http.StatusBadRequest, "This folder is inside another save location, or contains one. Choose a separate folder.")
	locationInvalid = refuse(http.StatusBadRequest, "Check the server, user and folder. Folders can contain letters, digits, dots, dashes, underscores and slashes.")
	locationOffline = refuse(http.StatusBadRequest, "Could not connect to the server. Check the address and port. After several failed logins, a server can block new attempts for a while.")
	locationHost    = refuse(http.StatusBadRequest, "The server identity has changed since you confirmed it. Check the fingerprint with your provider before continuing.")
	locationLogin   = refuse(http.StatusBadRequest, "The server refused the login. Check the user and password, or add TheBackup's public key to the server.")
	locationFolder  = refuse(http.StatusBadRequest, "Connected, but TheBackup could not write to this folder. Check the folder and its permissions.")
	locationBucket  = refuse(http.StatusBadRequest, "Could not open the bucket. Check the endpoint, bucket, region and access keys.")
	locationLocal   = refuse(http.StatusBadRequest, "Use a folder owned by root that other users cannot write to, outside system and TheBackup folders.")
)

// Only a server administrator reaches these actions. Show the actual cause
// beside the advice so a refused connection can be diagnosed.
type locationFailure struct{ advice, cause error }

func (f *locationFailure) Error() string { return f.advice.Error() + "\n" + f.cause.Error() }
func (f *locationFailure) Unwrap() error { return f.advice }
func because(advice, cause error) error {
	if cause == nil || errors.Is(cause, advice) {
		return advice
	}
	return &locationFailure{advice, cause}
}

var remoteFolder = regexp.MustCompile(`^/?[a-zA-Z0-9._-]+(/[a-zA-Z0-9._-]+)*$`)

type storageLocation struct {
	Name, Type               string
	Path                     string
	Host, User, Folder       string
	Port                     int
	Endpoint, Bucket, Region string
	AccessKey, SecretKey     string
	Password, Fingerprint    string
}
type locationCheck struct {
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

type objectCredentials struct{ AccessKey, SecretKey, Region string }

func (c objectCredentials) env() []string {
	return []string{"AWS_ACCESS_KEY_ID=" + c.AccessKey, "AWS_SECRET_ACCESS_KEY=" + c.SecretKey, "AWS_DEFAULT_REGION=" + c.Region}
}

// address returns a repository root without credentials.
func (l storageLocation) address() (string, error) {
	switch l.Type {
	case "local":
		if !filepath.IsAbs(l.Path) || !validRepo(l.Path) {
			return "", locationLocal
		}
		return l.Path, nil
	case "sftp":
		if l.Port < 1 || l.Port > 65535 || l.User == "" || !remoteFolder.MatchString(l.Folder) {
			return "", locationInvalid
		}
		u := url.URL{Scheme: "sftp", User: url.User(l.User), Host: net.JoinHostPort(l.Host, strconv.Itoa(l.Port)), Path: "/" + l.Folder}
		if _, err := parseSFTP(u.String()); err != nil {
			return "", locationInvalid
		}
		return u.String(), nil
	case "s3":
		if strings.ContainsAny(l.AccessKey+l.SecretKey+l.Region, "\r\n\x00") || l.AccessKey == "" || l.SecretKey == "" {
			return "", locationBucket
		}
		host := strings.TrimSuffix(strings.TrimPrefix(l.Endpoint, "https://"), "/")
		repo := "s3:https://" + host + "/" + l.Bucket
		if l.Folder != "" {
			repo += "/" + l.Folder
		}
		if strings.Contains(host, "/") || l.Folder != "" && !remoteFolder.MatchString(l.Folder) {
			return "", locationBucket
		}
		if _, _, err := objectLocation(repo); err != nil {
			return "", locationBucket
		}
		return repo, nil
	}
	return "", invalid
}

// Administrators need to see where backups go. Never show a password that
// was written into a hand-made address.
func shownAddress(repo string) string {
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
	file := filepath.Join(dir, sftpKeyFile)
	if err := private(file, false); err == nil {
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
	if err = os.WriteFile(file, pem.EncodeToMemory(block), 0600); err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(key)
}

func publicKey(s ssh.Signer) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.PublicKey()))) + " thebackup"
}

// dial never sends a credential before the caller has confirmed the host key.
func (l storageLocation) dial(ctx context.Context, auth ...ssh.AuthMethod) (*ssh.Client, ssh.PublicKey, error) {
	addr := net.JoinHostPort(l.Host, strconv.Itoa(l.Port))
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, because(locationOffline, err)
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
			return nil, nil, because(locationOffline, err)
		case ssh.FingerprintSHA256(host) != l.Fingerprint:
			return nil, host, locationHost
		}
		return nil, host, because(locationLogin, err)
	}
	return ssh.NewClient(c, channels, requests), host, nil
}

func (l storageLocation) probe(ctx context.Context) (*locationCheck, error) {
	if l.Port < 1 || l.Port > 65535 || !sshHost.MatchString(l.Host) && net.ParseIP(l.Host) == nil {
		return nil, locationInvalid
	}
	l.Fingerprint = ""
	_, host, err := l.dial(ctx)
	if host == nil {
		return nil, err
	}
	key, err := sftpSigner(configDir)
	if err != nil {
		return nil, err
	}
	print := ssh.FingerprintSHA256(host)
	return &locationCheck{Fingerprint: print, PublicKey: publicKey(key), Provider: knownProvider(l.Host, print)}, nil
}

// Append the public key over a connection that used the password.
func authorize(conn *ssh.Client, key ssh.Signer) error {
	files, err := sftp.NewClient(conn)
	if err != nil {
		return because(locationLogin, err)
	}
	defer files.Close()
	if _, err = files.Stat(".ssh"); errors.Is(err, os.ErrNotExist) {
		if err = files.Mkdir(".ssh"); err != nil {
			return because(locationLogin, err)
		}
		files.Chmod(".ssh", 0700)
	}
	f, err := files.OpenFile(".ssh/authorized_keys", os.O_WRONLY|os.O_CREATE|os.O_APPEND)
	if err != nil {
		return because(locationLogin, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return because(locationLogin, err)
	}
	if st.Size() == 0 {
		f.Chmod(0600)
	}
	// Seek explicitly. Some servers ignore the append flag.
	if _, err = f.Seek(st.Size(), 0); err != nil {
		return because(locationLogin, err)
	}
	if _, err = f.Write([]byte("\n" + publicKey(key) + "\n")); err != nil {
		return because(locationLogin, err)
	}
	return nil
}

// login offers the dedicated key first and the password second, on a single
// connection. Servers can block an address after repeated failed logins.
// The password is never written or logged.
func (l storageLocation) login(ctx context.Context) (*ssh.Client, ssh.PublicKey, error) {
	key, err := sftpSigner(configDir)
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

func (l storageLocation) connectSFTP(ctx context.Context) (ssh.PublicKey, error) {
	conn, host, err := l.login(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	files, err := sftp.NewClient(conn)
	if err != nil {
		return nil, because(locationFolder, err)
	}
	defer files.Close()
	if err = files.MkdirAll(l.Folder); err != nil {
		return nil, because(locationFolder, err)
	}
	test := path.Join(l.Folder, ".thebackup-test-"+token()[:12])
	f, err := files.OpenFile(test, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return nil, because(locationFolder, err)
	}
	_, err = f.Write([]byte("test"))
	if err = errors.Join(err, f.Close(), files.Remove(test)); err != nil {
		return nil, because(locationFolder, err)
	}
	return host, nil
}

func (l storageLocation) trust(dir string, host ssh.PublicKey) error {
	name := knownhosts.Normalize(net.JoinHostPort(l.Host, strconv.Itoa(l.Port)))
	line := knownhosts.Line([]string{name}, host)
	file := filepath.Join(dir, sftpHostsFile)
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
	tmp := file + ".new"
	if err = os.WriteFile(tmp, []byte(strings.Join(append(kept, line), "\n")+"\n"), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

func storageCredentials(dir string) (map[string]objectCredentials, error) {
	all := map[string]objectCredentials{}
	file := filepath.Join(dir, credentialsFile)
	if err := private(file, false); errors.Is(err, os.ErrNotExist) {
		return all, nil
	} else if err != nil {
		return nil, err
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err = readJSON(f, &all); err != nil || all == nil {
		return nil, invalid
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
		if backend(repo) != "s3" {
			continue
		}
		saved, err := storageCredentials(configDir)
		if err != nil || len(saved) == 0 {
			return r.Env
		}
		roots, err := storageRoots(configDir)
		if err != nil {
			return r.Env
		}
		for name, c := range saved {
			if base := strings.TrimSuffix(roots[name], "/"); base != "" && inside(base, repo) {
				return append(c.env(), r.Env...)
			}
		}
	}
	return r.Env
}

// sshIdentity adds the dedicated key and confirmed hosts to connections that
// use the sftp:// form. Aliases from root's SSH configuration are unchanged.
func sshIdentity(repo string) []string {
	if !strings.HasPrefix(repo, "sftp://") {
		return nil
	}
	key := filepath.Join(configDir, sftpKeyFile)
	if private(key, false) != nil {
		return nil
	}
	return []string{"-i", key, "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oUserKnownHostsFile=" + filepath.Join(configDir, sftpHostsFile) + " /root/.ssh/known_hosts"}
}

func (r Repository) sshOptions() []string {
	repos := []string{r.Repo}
	for _, kv := range r.Env {
		if source, ok := strings.CutPrefix(kv, "RESTIC_FROM_REPOSITORY="); ok {
			repos = append(repos, source)
		}
	}
	for _, repo := range repos {
		if args := sshIdentity(repo); args != nil {
			// restic parses the option as CSV before splitting words, so
			// double quotes are not available here.
			for i, a := range args {
				if strings.Contains(a, " ") {
					args[i] = "'" + a + "'"
				}
			}
			return []string{"-o", "sftp.args=" + strings.Join(args, " ")}
		}
	}
	return nil
}

func (s *Service) saveLocation(ctx context.Context, book storageBook, l storageLocation) error {
	if !username.MatchString(l.Name) || l.Name == "local" {
		return invalid
	}
	base, err := l.address()
	if err != nil {
		return err
	}
	roots, err := storageRoots(configDir)
	if err != nil {
		return err
	}
	if current, exists := book.profiles[l.Name]; exists && (l.Type != "s3" || current.base != base) {
		return locationTaken
	}
	for name, other := range book.profiles {
		if name != l.Name && other.base != "" && (inside(other.base, base) || inside(base, other.base)) {
			return locationOverlap
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	switch l.Type {
	case "local":
		if prepareStorage(base) != nil {
			return locationLocal
		}
	case "sftp":
		host, err := l.connectSFTP(ctx)
		if err != nil {
			return err
		}
		if err = l.trust(configDir, host); err != nil {
			return err
		}
	case "s3":
		c := objectCredentials{l.AccessKey, l.SecretKey, l.Region}
		if c.Region == "" {
			c.Region = "us-east-1"
		}
		store, err := (Repository{Account: Account{Repo: base}, Env: c.env()}).openObjects()
		if err != nil {
			return locationBucket
		}
		defer store.client.CloseIdleConnections()
		if err = store.verify(ctx); err != nil {
			return because(locationBucket, err)
		}
		saved, err := storageCredentials(configDir)
		if err != nil {
			return err
		}
		saved[l.Name] = c
		if err = writeJSON(filepath.Join(configDir, credentialsFile), saved); err != nil {
			return err
		}
	}
	delete(roots, "local")
	roots[l.Name] = base
	return writeJSON(filepath.Join(configDir, "destinations"), roots)
}

// removeLocation forgets an unused address. Stored data stays in place.
func (s *Service) removeLocation(book storageBook, q Request) error {
	p, ok := book.profiles[q.Destination]
	if !ok || p.Root != "" || p.Name == "local" || q.Approval != p.Version {
		return storageChanged
	}
	for _, entry := range s.storageView(book).Profiles {
		if entry.Name == p.Name && (entry.Accounts != 0 || entry.Groups != 0) || entry.Root == p.Name {
			return storageInUse
		}
	}
	if p.LockDays != 0 {
		return lockReview
	}
	roots, err := storageRoots(configDir)
	if err != nil {
		return err
	}
	delete(roots, "local")
	delete(roots, p.Name)
	if err = writeJSON(filepath.Join(configDir, "destinations"), roots); err != nil {
		return err
	}
	if _, ok = book.rules[p.Name]; ok {
		delete(book.rules, p.Name)
		if err = writeJSON(filepath.Join(configDir, storageFile), book.rules); err != nil {
			return err
		}
	}
	saved, err := storageCredentials(configDir)
	if err != nil {
		return err
	}
	if _, ok = saved[p.Name]; ok {
		delete(saved, p.Name)
		return writeJSON(filepath.Join(configDir, credentialsFile), saved)
	}
	return nil
}
