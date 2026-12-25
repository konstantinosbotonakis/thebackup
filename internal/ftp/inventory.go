package ftp

import (
	"bytes"
	"context"
	"encoding/json"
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

// parseFTP returns the individual logins and, apart from them, those whose
// quota the list rounds. cPanel keeps bytes, so 500 MB appear there as 476.84.
func parseFTP(a account.Account, daemon *Server, rows []ftpRow) ([]Account, []*Account, error) {
	accounts := make([]Account, 0, len(rows))
	var rounded []*Account
	daemon.Reserved = make(map[string]bool)
	seen := map[string]bool{}
	for _, row := range rows {
		name := strings.ToLower(row.ServerLogin)
		if row.ServerLogin != "" && seen[row.ServerLogin] {
			return nil, nil, Unavailable
		}
		seen[row.ServerLogin] = true
		// A login with capital letters stays under cPanel's control. It must
		// not keep the others from being saved and restored.
		if row.AcctType != "sub" || row.ServerLogin != name {
			daemon.Reserved[name] = true
			continue
		}
		if name == "" {
			return nil, nil, Unavailable
		}
		if !Login(name, a.Name) {
			continue
		}
		if user, _, _ := strings.Cut(name, "@"); row.Login != user && row.Login != name {
			return nil, nil, Unavailable
		}
		dir := strings.TrimSuffix(row.RelDir, "/")
		if !ftpFolder(dir) || strings.TrimSuffix(row.Dir, "/") != filepath.Join(a.Home, dir) {
			dir = ""
		}
		accounts = append(accounts, Account{name, dir, NoFTPQuota})
		if *daemon.Supports.Quota == 1 {
			entry := &accounts[len(accounts)-1]
			raw := row.Quota
			if raw == "" {
				raw = row.DiskQuota
			}
			quota, ok := ftpQuota(raw)
			if row.DiskQuota != "" && row.Quota != "" {
				other, consistent := ftpQuota(row.DiskQuota)
				ok = ok && consistent && other == quota
			}
			if entry.QuotaMB = quota; !ok {
				entry.QuotaMB = UnknownFTPQuota
				rounded = append(rounded, entry)
			}
		}
	}
	return accounts, rounded, nil
}

// Inventory lists the individual logins. With a name it finds out the exact
// quota of that login only.
func Inventory(ctx context.Context, a account.Account, only string) (Server, []Account, error) {
	var daemon Server
	var rows []ftpRow
	if system.Together(
		func() error { return a.UAPI(ctx, "Ftp", "get_ftp_daemon_info", nil, &daemon) },
		func() error { return a.UAPI(ctx, "Ftp", "list_ftp_with_disk", nil, &rows) },
	) != nil || daemon.Enabled != 1 || (daemon.Name != "pure-ftpd" && daemon.Name != "proftpd") ||
		daemon.Supports.Quota == nil || (*daemon.Supports.Quota != 0 && *daemon.Supports.Quota != 1) || rows == nil || len(rows) > 4096 {
		return daemon, nil, Unavailable
	}
	accounts, rounded, err := parseFTP(a, &daemon, rows)
	if err != nil {
		return daemon, nil, err
	}
	if only != "" {
		rounded = slices.DeleteFunc(rounded, func(e *Account) bool { return e.Login != only })
	}
	for batch := range slices.Chunk(rounded, 32) {
		exactQuotas(ctx, a, batch)
	}
	slices.SortFunc(accounts, func(x, y Account) int { return strings.Compare(x.Login, y.Login) })
	return daemon, accounts, nil
}

// exactQuotas asks for a group of quotas in one call. If one of them fails,
// cPanel stops there, and each login is asked for on its own.
func exactQuotas(ctx context.Context, a account.Account, group []*Account) {
	commands := map[string]string{}
	arguments := make([]map[string]string, len(group))
	for i, e := range group {
		user, domain, _ := strings.Cut(e.Login, "@")
		arguments[i] = map[string]string{"account": user, "domain": domain}
		command, _ := json.Marshal([]any{"Ftp", "get_quota", arguments[i]})
		commands[account.BatchKey(i)] = string(command)
	}
	var results []struct {
		Status int
		Errors []json.RawMessage
		Data   json.RawMessage
	}
	if len(group) > 1 && a.UAPI(ctx, "Batch", "strict", commands, &results) != nil || len(results) != len(group) {
		results = nil
	}
	for i, e := range group {
		// The quota is a text, but some answers turn digits into a number.
		var exact json.RawMessage
		if results != nil && results[i].Status == 1 && len(results[i].Errors) == 0 {
			exact = results[i].Data
		} else if a.UAPI(ctx, "Ftp", "get_quota", arguments[i], &exact) != nil {
			continue
		}
		if quota, ok := ftpQuota(strings.Trim(string(exact), `"`)); ok {
			e.QuotaMB = quota
		}
	}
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
	_, entries, err := Inventory(ctx, r.Account, "")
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
