package files

import (
	"context"
	"errors"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"

	"thebackup/internal/account"

	"golang.org/x/sys/unix"
)

// WebClosed means that the files are back and the website is not.
var WebClosed = errors.New("The files are back, but the web server cannot read their folder yet, so the website may show an error. The administrator has to give the folder to the web server again.")

// OpenToWeb gives new folders of a website to the group of the web server.
// cPanel closes them for everybody else, its packager does not save the group,
// and an account cannot set it. This runs as root, so it follows no link and
// touches only folders of the account.
func OpenToWeb(ctx context.Context, a account.Account, plan Plan) error {
	folders := newFolders(plan)
	if len(folders) == 0 {
		return nil
	}
	// The administrator can switch this protection off for the whole server.
	if _, err := os.Lstat("/var/cpanel/fileprotect"); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	sites, err := siteFolders(ctx, a)
	if err != nil {
		return err
	}
	folders = slices.DeleteFunc(folders, func(p string) bool { return !servesWeb(p, sites) })
	if len(folders) == 0 {
		return nil
	}
	group, err := user.LookupGroup("nobody")
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil {
		return err
	}
	root, err := unix.Open(a.Home, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer unix.Close(root)
	var failed error
	for _, p := range folders {
		failed = errors.Join(failed, giveFolder(root, p, a.UID, gid))
	}
	return failed
}

func newFolders(plan Plan) []string {
	var folders []string
	for _, item := range plan.Items {
		if item.Action == "mkdir" {
			folders = append(folders, item.Path)
		}
	}
	return folders
}

// siteFolders are the folders of all domains, relative to the home folder.
func siteFolders(ctx context.Context, a account.Account) ([]string, error) {
	type site struct {
		Folder string `json:"documentroot"`
	}
	var list struct {
		Main  site   `json:"main_domain"`
		Addon []site `json:"addon_domains"`
		Sub   []site `json:"sub_domains"`
	}
	if err := a.UAPI(ctx, "DomainInfo", "domains_data", nil, &list); err != nil {
		return nil, err
	}
	var folders []string
	for _, s := range slices.Concat([]site{list.Main}, list.Addon, list.Sub) {
		if p, ok := strings.CutPrefix(s.Folder, a.Home+"/"); ok {
			folders = append(folders, p)
		}
	}
	return folders, nil
}

// servesWeb follows cPanel: the folder of a website, those on the way to it and
// the ones with the passwords of protected folders.
func servesWeb(p string, sites []string) bool {
	return p == ".htpasswds" || strings.HasPrefix(p, ".htpasswds/") ||
		slices.ContainsFunc(sites, func(site string) bool { return p == site || strings.HasPrefix(site, p+"/") })
}

func giveFolder(root int, p string, uid uint32, gid int) error {
	fd, err := DirectoryFD(root, p, false)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var stat unix.Stat_t
	if err = unix.Fstat(fd, &stat); err != nil || stat.Uid != uid {
		return err
	}
	return unix.Fchown(fd, -1, gid)
}
