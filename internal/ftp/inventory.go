package ftp

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"thebackup/internal/account"
	"thebackup/internal/files"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"

	"golang.org/x/sys/unix"
)

const maxFTPFile = 4 << 20
const NoFTPQuota = -1
const UnknownFTPQuota = -2

var Unavailable = refuse.New(http.StatusBadRequest, "cPanel could not confirm the FTP accounts or daemon settings")
var NoIndex = refuse.New(http.StatusBadRequest, "this backup has no verified FTP account inventory")
var Changed = refuse.New(http.StatusConflict, "FTP access or directory changed since review. Compare the accounts again")
var Rejected = errors.New("cPanel did not apply the FTP change")
var Unverified = errors.New("the FTP settings could not be verified")
var ftpUserName = regexp.MustCompile("^[a-z0-9][a-z0-9_.-]{0,63}$")

type Account struct {
	Login, Folder string
	QuotaMB       int
}

type ftpIndex struct {
	Version int
	Source  account.Identity
	Entries []Account
}

type Server struct {
	Reserved map[string]bool `json:"-"`
	Name     string
	Enabled  int
	Supports struct{ Quota *int }
}

type ftpRow struct {
	AcctType, Login, ServerLogin, Dir, RelDir string
	DiskQuota                                 string
	Quota                                     string `json:"_diskquota"`
}

func Login(name, account string) bool {
	local, domain, ok := strings.Cut(name, "@")
	return ok && plan.ZoneName(domain) && ftpUserName.MatchString(local) && !strings.Contains(local, "..") && !strings.HasSuffix(local, ".") &&
		local != account && local != "root" && local != "ftp" && local != "anonymous" && local != account+"_logs"
}

func ftpFolder(dir string) bool {
	if !system.ValidPath(dir) || !utf8.ValidString(dir) || strings.TrimSpace(dir) != dir || strings.ContainsAny(dir, ":|") {
		return false
	}
	for _, part := range strings.Split(dir, "/") {
		if strings.HasPrefix(part, ".") || strings.TrimSpace(part) != part || strings.IndexFunc(part, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) }) >= 0 {
			return false
		}
	}
	switch strings.SplitN(dir, "/", 2)[0] {
	case "mail", "etc", "ssl":
		return false
	}
	return true
}

// Pin the directory identity during review. Never follow a symlink, allow
// the account home as a whole, or create a missing path as root.
func Directory(a account.Account, dir string) (string, error) {
	if !ftpFolder(dir) {
		return "", refuse.Denied
	}
	return OwnedDirectory(a, dir, false)
}

// For a missing mailbox, pin the deepest existing parent and require the
// target to remain absent. A dangling symlink never counts as a missing path.
func OwnedDirectory(a account.Account, dir string, missing bool) (string, error) {
	if !system.ValidPath(dir) || !filepath.IsAbs(a.Home) || filepath.Clean(a.Home) != a.Home || a.Home == "/" {
		return "", refuse.Denied
	}
	root, err := unix.Open("/", unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	defer unix.Close(root)
	fd, err := files.DirectoryFD(root, strings.TrimPrefix(a.Home, "/"), false)
	if err != nil {
		return "", refuse.Denied
	}
	defer func() { unix.Close(fd) }()
	var st unix.Stat_t
	safe := func() bool {
		return unix.Fstat(fd, &st) == nil && st.Uid == a.UID && st.Mode&0002 == 0 && (st.Mode&0020 == 0 || st.Gid == a.GID)
	}
	if !safe() {
		return "", refuse.Denied
	}
	for part := range strings.SplitSeq(dir, "/") {
		next, err := unix.Openat(fd, part, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if missing && err == unix.ENOENT {
			return system.ReviewDigest([]any{st.Dev, st.Ino, part}), nil
		}
		if err != nil {
			return "", refuse.Denied
		}
		unix.Close(fd)
		fd = next
		if !safe() {
			return "", refuse.Denied
		}
	}
	if missing {
		return "", refuse.Denied
	}
	return system.ReviewDigest([]any{st.Dev, st.Ino}), nil
}

func ftpQuota(value string) (int, bool) {
	if value == "unlimited" {
		return 0, true
	}
	whole, frac, dot := strings.Cut(value, ".")
	if dot && frac != "00" && frac != "0" {
		return 0, false
	}
	n, err := strconv.ParseUint(whole, 10, 31)
	return int(n), err == nil
}

func Inventory(ctx context.Context, a account.Account) (Server, []Account, error) {
	var daemon Server
	if a.UAPI(ctx, "Ftp", "get_ftp_daemon_info", nil, &daemon) != nil || daemon.Enabled != 1 ||
		(daemon.Name != "pure-ftpd" && daemon.Name != "proftpd") || daemon.Supports.Quota == nil || (*daemon.Supports.Quota != 0 && *daemon.Supports.Quota != 1) {
		return daemon, nil, Unavailable
	}
	var rows []ftpRow
	if a.UAPI(ctx, "Ftp", "list_ftp_with_disk", nil, &rows) != nil || rows == nil || len(rows) > 4096 {
		return daemon, nil, Unavailable
	}
	var accounts []Account
	daemon.Reserved = make(map[string]bool)
	seen := map[string]bool{}
	for _, row := range rows {
		name := strings.ToLower(row.ServerLogin)
		if name != "" && seen[name] {
			return daemon, nil, Unavailable
		}
		seen[name] = true
		if row.AcctType != "sub" {
			daemon.Reserved[name] = true
			continue
		}
		if name == "" {
			return daemon, nil, Unavailable
		}
		user, domain, _ := strings.Cut(name, "@")
		if !Login(name, a.Name) {
			continue
		}
		if row.ServerLogin != name || row.Login != user && row.Login != name {
			return daemon, nil, Unavailable
		}
		dir := strings.TrimSuffix(row.RelDir, "/")
		if !ftpFolder(dir) || strings.TrimSuffix(row.Dir, "/") != filepath.Join(a.Home, dir) {
			dir = ""
		}
		quota := NoFTPQuota
		if *daemon.Supports.Quota == 1 {
			raw := row.Quota
			if raw == "" {
				raw = row.DiskQuota
			}
			var ok bool
			quota, ok = ftpQuota(raw)
			if row.DiskQuota != "" && row.Quota != "" {
				other, consistent := ftpQuota(row.DiskQuota)
				ok = ok && consistent && other == quota
			}
			if !ok {
				var exact string
				if a.UAPI(ctx, "Ftp", "get_quota", map[string]string{"account": user, "domain": domain}, &exact) != nil {
					exact = ""
				}
				if quota, ok = ftpQuota(exact); !ok {
					quota = UnknownFTPQuota
				}
			}
		}
		accounts = append(accounts, Account{name, dir, quota})
	}
	slices.SortFunc(accounts, func(x, y Account) int { return strings.Compare(x.Login, y.Login) })
	return daemon, accounts, nil
}

// Preserve the UAPI identity and quota alongside the native cpmove files.
// Never copy a password or hash into the inventory. A full account capture
// can still run when the host has disabled FTP.
func StageFTP(ctx context.Context, r storage.Repository, dir string, item plan.BackupPlan) error {
	explicit := item.Scope.Has("ftp")
	if !explicit && item.ID != "" && !item.Scope.Has("account") {
		return nil
	}
	file := filepath.Join(dir, plan.FTPIndexName)
	if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		return refuse.Invalid
	}
	_, entries, err := Inventory(ctx, r.Account)
	if err != nil {
		if explicit {
			return err
		}
		return nil
	}
	return system.WriteJSON(file, ftpIndex{1, r.Identity, entries})
}

func SavedFTP(ctx context.Context, r storage.Repository, point string) (ftpIndex, []byte, error) {
	var index ftpIndex
	_, nodes, err := r.Browse(ctx, point, "")
	if err != nil {
		return index, nil, err
	}
	read := func(name string) ([]byte, error) {
		i := slices.IndexFunc(nodes, func(n storage.Node) bool { return n.Name == name })
		if i < 0 || nodes[i].Type != "file" {
			return nil, refuse.Missing
		}
		if nodes[i].Size < 0 || nodes[i].Size > maxFTPFile {
			return nil, refuse.TooLarge
		}
		var data system.Bounded
		if err := r.Run(ctx, r.Work, &data, "dump", point, "/"+name); err != nil {
			clear(data.Bytes())
			return nil, err
		}
		if int64(data.Len()) != nodes[i].Size {
			clear(data.Bytes())
			return nil, refuse.Invalid
		}
		return data.Bytes(), nil
	}
	raw, err := read(plan.FTPIndexName)
	if errors.Is(err, refuse.Missing) {
		return index, nil, NoIndex
	}
	if err != nil {
		return index, nil, err
	}
	if system.ReadJSON(bytes.NewReader(raw), &index) != nil || index.Version != 1 || index.Source.Name != r.Name ||
		index.Source.UID == 0 || index.Source.GID == 0 || !filepath.IsAbs(index.Source.Home) || filepath.Clean(index.Source.Home) != index.Source.Home ||
		index.Source.Home == "/" || len(index.Entries) > 4096 {
		return index, nil, refuse.Invalid
	}
	seen := map[string]bool{}
	for _, e := range index.Entries {
		if !Login(e.Login, r.Name) || seen[e.Login] || e.Folder != "" && !ftpFolder(e.Folder) || e.QuotaMB < UnknownFTPQuota || e.QuotaMB > 2147483647 {
			return index, nil, refuse.Invalid
		}
		seen[e.Login] = true
	}
	passwords, err := read("proftpdpasswd")
	if errors.Is(err, refuse.Missing) {
		return index, nil, nil
	}
	return index, passwords, err
}

// Pass through only a supported cPanel hash from an unambiguous active
// record. Never decode, display or include this field in a queued job.
var ftpPasswordFormat = regexp.MustCompile("^\\$6\\$[./a-zA-Z0-9]{1,16}\\$[./a-zA-Z0-9]{86}$")

func (idx ftpIndex) SavedPasswords(data []byte) map[string][]byte {
	result := map[string][]byte{}
	users := map[string]Account{}
	for _, e := range idx.Entries {
		users[e.Login] = e
	}
	seen := map[string]bool{}
	for row := range bytes.SplitSeq(data, []byte("\n")) {
		fields := bytes.SplitN(row, []byte(":"), 8)
		login := string(fields[0])
		e, ok := users[login]
		if !ok {
			continue
		}
		duplicate := seen[login]
		seen[login] = true
		if duplicate {
			delete(result, login)
			continue
		}
		if len(fields) != 7 || !ftpPasswordFormat.Match(fields[1]) || e.Folder == "" ||
			string(fields[2]) != strconv.FormatUint(uint64(idx.Source.UID), 10) || string(fields[3]) != strconv.FormatUint(uint64(idx.Source.GID), 10) ||
			strings.TrimSuffix(string(fields[5]), "/") != filepath.Join(idx.Source.Home, e.Folder) {
			continue
		}
		result[login] = fields[1]
	}
	return result
}
