package account

import (
	"archive/tar"
	"bufio"
	"io"
	"path"
	"strings"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// The last check before cPanel reads the package as root. Whoever controls the
// storage place also controls what is in it, so accept only plain files and
// folders of this account, and links only inside its home folder.
func CheckAccountPackage(in io.Reader, name string) error {
	tr := tar.NewReader(in)
	prefix := "cpmove-" + name + "/"
	var home, config bool
	links := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || !strings.HasPrefix(h.Name, prefix) {
			return refuse.AccountPackageInvalid
		}
		p := strings.TrimSuffix(strings.TrimPrefix(h.Name, prefix), "/")
		if p == "" && h.Name == prefix && h.Typeflag == tar.TypeDir {
			continue
		}
		if !system.SafeName(p) || !strings.HasPrefix(p, "homedir/") && !system.ValidPath(p) {
			return refuse.AccountPackageInvalid
		}
		for up := p; up != "."; up = path.Dir(up) {
			if links[up] {
				return refuse.AccountPackageInvalid
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
		case tar.TypeReg:
			if h.Mode&06000 != 0 {
				return refuse.AccountPackageInvalid
			}
		case tar.TypeSymlink:
			if !system.ValidLink(h.Linkname) || !strings.HasPrefix(p, "homedir/") {
				return refuse.AccountPackageInvalid
			}
			links[p] = true
		default:
			return refuse.AccountPackageInvalid
		}
		switch {
		case p == "homedir":
			if home || h.Typeflag != tar.TypeDir {
				return refuse.AccountPackageInvalid
			}
			home = true
		case p == "cp":
			if h.Typeflag != tar.TypeDir {
				return refuse.AccountPackageInvalid
			}
		case strings.HasPrefix(p, "cp/"):
			if config || p != "cp/"+name || h.Typeflag != tar.TypeReg || h.Size < 1 || h.Size > 4<<20 {
				return refuse.AccountPackageInvalid
			}
			lines := bufio.NewScanner(tr)
			for lines.Scan() {
				if key, value, ok := strings.Cut(lines.Text(), "="); ok && key == "USER" && value != name {
					return refuse.AccountPackageInvalid
				}
			}
			if lines.Err() != nil {
				return refuse.AccountPackageInvalid
			}
			config = true
		}
	}
	if !home || !config {
		return refuse.AccountPackageInvalid
	}
	_, err := io.Copy(io.Discard, in)
	return err
}
